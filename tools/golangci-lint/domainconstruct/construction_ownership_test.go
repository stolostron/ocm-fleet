package domainconstruct_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/stolostron/ocm-fleet/tools/golangci-lint/domainconstruct"
)

func TestOwnershipMatchesGoWrites(t *testing.T) {
	var source, driver strings.Builder
	source.WriteString(`package main

type row struct{ items []int }

//domain:constructors NewRecord
type Record struct{ row row } // want Record:"requires constructors"

func NewRecord() Record { return Record{row{[]int{1}}} }

`)
	driver.WriteString(`package main

import "fmt"

func main() {
`)
	cases := []struct {
		name, setup, change, target string
	}{
		{"CopiedRow", "copy := record.row", "", "copy.items"},
		{"ReplaceField", "copy := record.row", "copy.items = other", "copy.items"},
		{"FillField", "var copy row; copy.items = other", "copy.items = record.row.items", "copy.items"},
		{"AliasedSlot", "view := slots", "", "view[0]"},
		{"OtherSlot", "view := slots", "", "view[1]"},
		{"View", "view := slots[1:]", "", "view[0]"},
		{"Replace", "view := slots[1:]", "view[0] = other", "slots[1]"},
		{"ReplaceAlias", "view := slots[1:]", "slots[1] = other", "view[0]"},
		{"Rebind", "view := slots", "view = [][]int{other, other}", "view[0]"},
		{"CopyBeforeRebind", "view := slots; alias := view", "view = [][]int{other, other}", "alias[0]"},
		{"JoinViews", "view := slots[:1]", "view = slots[1:]", "view[0]"},
		{"ReplaceJoinedView", "view := slots[:1]", "view = slots[1:]", "view[0]"},
		{"ReplaceBeforeJoinedAliasRead", "view := slots[:1]; alias := view", "view = slots[1:]; alias = view", "alias[0]"},
		{"CopiedSliceField", "copy := struct{ rows [][]int }{slots}; alias := copy; view := copy.rows[1:]", "view[0] = other", "alias.rows[1]"},
		{"FreshStore", "view := make([][]int, 2); view[0], view[1] = other, other; alias := view", "view[0] = record.row.items; view[1] = record.row.items", "alias[0]"},
		{"SelectedRowPointer", "rows := []row{{slots[0]}, {slots[1]}}; selected := &rows[0]", "selected = &rows[1]", "selected.items"},
	}
	writeLines := make(map[int]string)
	count := 0
	for _, test := range cases {
		for _, swapped := range []bool{false, true} {
			for _, rewrite := range []bool{false, true} {
				name := fmt.Sprintf("case%d", count)
				fmt.Fprintf(&source, "func %s(record Record, other []int, branch bool) {\n", name)
				first, second := "record.row.items", "other"
				if swapped {
					first, second = second, first
				}
				if strings.Contains(test.setup, "slots") {
					fmt.Fprintf(&source, "slots := [][]int{%s, %s}\n", first, second)
				}
				fmt.Fprintln(&source, test.setup)
				if test.change != "" {
					condition := "branch"
					if rewrite {
						condition = "!branch"
					}
					fmt.Fprintf(&source, "if %s { %s }\n", condition, test.change)
				}
				if test.name == "ReplaceJoinedView" || test.name == "ReplaceBeforeJoinedAliasRead" {
					fmt.Fprintln(&source, "view[0] = other")
				}
				target := test.target
				if rewrite {
					fmt.Fprintf(&source, "items := %s\n", target)
					target = "items"
				}
				line := strings.Count(source.String(), "\n") + 1
				fmt.Fprintf(&source, "%s[0] = 7\n}\n\n", target)
				writeLines[line] = fmt.Sprintf("%s/swapped=%v/rewrite=%v", test.name, swapped, rewrite)
				for _, branch := range []bool{false, true} {
					fmt.Fprintf(&driver, "{ record, other := NewRecord(), []int{1}; %s(record, other, %v); fmt.Println(record.row.items[0] == 7, other[0] == 7) }\n", name, branch != rewrite)
				}
				count++
			}
		}
	}
	driver.WriteString("}\n")
	dir, cleanup, err := analysistest.WriteFiles(map[string]string{"ownership/writes.go": source.String()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	runner := filepath.Join(t.TempDir(), "run.go")
	if err := os.WriteFile(runner, []byte(driver.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	writes := filepath.Join(dir, "src", "ownership", "writes.go")
	// go run requires named source files to share a directory. Keep the driver
	// out of the analyzer fixture so observing the result adds no operations.
	runtimeSource := filepath.Join(filepath.Dir(runner), "writes.go")
	if err := os.WriteFile(runtimeSource, []byte(source.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := exec.CommandContext(t.Context(), "go", "run", runtimeSource, runner).CombinedOutput()
	if err != nil {
		t.Fatalf("run generated writes: %v\n%s", err, output)
	}
	observations := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(observations) != count*2 {
		t.Fatalf("got %d Go observations, want %d", len(observations), count*2)
	}
	lines := strings.Split(source.String(), "\n")
	next := 0
	for i, line := range lines {
		if _, write := writeLines[i+1]; !write {
			continue
		}
		protected := 0
		for _, observed := range observations[next : next+2] {
			switch observed {
			case "true false":
				protected++
			case "false true":
			default:
				t.Fatalf("expected exactly one changed backing store, got %q", observed)
			}
		}
		next += 2
		if protected != 0 {
			certainty := "possible"
			if protected == 2 {
				certainty = "known"
			}
			pattern := fmt.Sprintf(`(?s)rule: domainconstruct[.]field-write; certainty: %s; reason: protected-field.*operation: assignment;.*type: "ownership[.]Record"`, certainty)
			lines[i] = line + fmt.Sprintf(" // want %q", pattern)
		}
	}
	if err := os.WriteFile(writes, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	results := analysistest.Run(t, dir, domainconstruct.Analyzer, "ownership")
	if t.Failed() {
		for _, result := range results {
			for _, finding := range result.Diagnostics {
				line := result.Pass.Fset.Position(finding.Pos).Line
				t.Logf("%s (line %d): %s", writeLines[line], line, finding.Message)
			}
		}
	}
}
