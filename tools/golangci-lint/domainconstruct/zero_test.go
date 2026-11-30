package domainconstruct_test

import (
	"fmt"
	"go/ast"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/stolostron/ocm-fleet/tools/golangci-lint/domainconstruct"
)

func TestGenericCollectionStorage(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), domainconstruct.ZeroAnalyzer, "genericstorage")
}

func TestLateZeroOperands(t *testing.T) {
	const fields = 192
	var declarations strings.Builder
	for index := range fields {
		fmt.Fprintf(&declarations, "F%d ID\n", index)
	}
	values := strings.Repeat("valid,", fields)
	source := fmt.Sprintf(`package callbudget

//domain:constructors NewID
type ID string

func NewID(raw string) ID { return ID(raw) }

type Wide struct { %s }

func first(Wide, ID) {}
func reverse(ID, Wide) {}
func collection(Wide, []ID) {}

//domain:presence
func lookupID(valid ID, found bool) (ID, bool) {
	if found {
		return valid, true
	}
	return "", false
}

func Use(valid ID) {
	first(Wide{%s}, "") // want "argument is an empty callbudget.ID"
	reverse("", Wide{%s}) // want "argument is an empty callbudget.ID"
}

func UseCollection(valid ID, found bool) {
	id, _ := lookupID(valid, found)
	collection(Wide{%s}, []ID{id}) // want "argument may contain an empty callbudget.ID"
}

func UseKnownCollection(valid ID) {
	collection(Wide{%s}, []ID{""}) // want "argument contains an empty callbudget.ID"
}

func Store(m map[Wide]ID, valid ID) {
	m[Wide{%s}] = "" // want "map value is an empty callbudget.ID"
}

func Return(valid ID) (Wide, ID) {
	return Wide{%s}, "" // want "return produces an empty callbudget.ID"
}

func ReturnReverse(valid ID) (ID, Wide) {
	return "", Wide{%s} // want "return produces an empty callbudget.ID"
}
`, declarations.String(), values, values, values, values, values, values, values)
	dir, cleanup, err := analysistest.WriteFiles(map[string]string{"callbudget/callbudget.go": source})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	analysistest.Run(t, dir, domainconstruct.ZeroAnalyzer, "callbudget")
}

func TestZeroFlow(t *testing.T) {
	results := analysistest.Run(t, analysistest.TestData(), domainconstruct.ZeroAnalyzer,
		"zeroflow", "zeroclient", "zeromutator")
	expectations := map[string]struct {
		source   string
		reason   string
		mutation string
		origin   string
		steps    []string
	}{
		"MutationThroughVariadic": {
			reason:   "zero-initialized-storage",
			mutation: "Scan may modify raw; nonzero initialization afterward is unproven",
			steps:    []string{"source", "mutation", "conversion", "assignment", "use"},
		},
		"MutatedZeroElements": {
			reason:   "zero-initialized-storage",
			mutation: "mutate may modify collection elements; nonzero initialization afterward is unproven",
			steps:    []string{"source", "mutation", "use"},
		},
		"MutationPreservesRawInputSource": {
			reason:   "input-may-be-zero",
			mutation: "mutate may modify raw; nonzero initialization afterward is unproven",
			steps:    []string{"source", "mutation", "conversion", "use"},
		},
		"UnknownMutationOfRawStorage": {
			reason:   "input-may-be-zero",
			origin:   "raw storage raw has no domain construction contract",
			mutation: "mutate may modify raw; nonzero initialization afterward is unproven",
			steps:    []string{"source", "mutation", "conversion", "use"},
		},
		"MutationPreservesClearedSource": {
			reason:   "cleared-element",
			origin:   "clear sets collection elements to zero",
			mutation: "mutate may modify collection elements; nonzero initialization afterward is unproven",
			steps:    []string{"source", "mutation", "use"},
		},
		"PrimitiveFieldMayBeZero":       {source: "input.Raw", steps: []string{"source", "conversion", "use"}},
		"NestedPrimitiveFieldMayBeZero": {source: "input.Metadata.Name", steps: []string{"source", "conversion", "use"}},
		"RawReceiverFieldMayBeZero":     {source: "s.Name", steps: []string{"source", "conversion", "use"}},
	}
	for _, result := range results {
		if result.Err != nil || result.Pass == nil {
			continue
		}
		if result.Pass.Pkg.Path() == "zeroflow" {
			missing := map[string]bool{
				"diagnostic_positions.go": true,
				"diagnostic_labels.go":    true,
				"diagnostic_names.go":     true,
			}
			for _, file := range result.Pass.Files {
				delete(missing, filepath.Base(result.Pass.Fset.Position(file.Pos()).Filename))
			}
			for filename := range missing {
				t.Errorf("zeroflow is missing fixture %s", filename)
			}
		}
		checkUsePositions(t, result)
		checkUseLabels(t, result)
		checkValueNames(t, result)
		for _, finding := range result.Diagnostics {
			if finding.Category != "domainzero.invalid-zero" &&
				!strings.Contains(finding.Message, "| rule: "+finding.Category+"; certainty: known;") {
				t.Errorf("convention and policy violations must have known certainty: %s", finding.Message)
			}
		}
		for _, file := range result.Pass.Files {
			for _, declaration := range file.Decls {
				function, ok := declaration.(*ast.FuncDecl)
				if !ok {
					continue
				}
				want, ok := expectations[function.Name.Name]
				if !ok {
					continue
				}
				found := false
				for _, diagnostic := range result.Diagnostics {
					if diagnostic.Pos < function.Pos() || diagnostic.Pos > function.End() ||
						!strings.Contains(diagnostic.Message, "; certainty: possible;") {
						continue
					}
					found = true
					if function.Name.Name == "RawReceiverFieldMayBeZero" {
						for _, text := range []string{
							"return may produce an empty zeroflow.ID; empty values are invalid",
							"| rule: domainzero.invalid-zero; certainty: possible; reason: input-may-be-zero",
							`| operation: return; value: "s.Name"; type: "zeroflow.ID"; path: ""`,
						} {
							if !strings.Contains(diagnostic.Message, text) {
								t.Errorf("receiver field finding missing %q: %s", text, diagnostic.Message)
							}
						}
					}
					if diagnostic.Category != "domainzero.invalid-zero" {
						t.Errorf("%s category = %q, want domainzero.invalid-zero", function.Name.Name, diagnostic.Category)
					}
					if want.reason != "" && !strings.Contains(diagnostic.Message, "; reason: "+want.reason+"\n") {
						t.Errorf("%s lost its source reason %s: %s", function.Name.Name, want.reason, diagnostic.Message)
					}
					for kind, detail := range map[string]string{"mutation": want.mutation, "source": want.origin} {
						if detail == "" {
							continue
						}
						present := false
						for _, related := range diagnostic.Related {
							if related.Message == kind+": "+detail && related.Pos.IsValid() {
								present = true
							}
						}
						if !present {
							t.Errorf("%s diagnostic has no %s record %q", function.Name.Name, kind, detail)
						}
					}
					for _, kind := range want.steps {
						present := false
						for _, related := range diagnostic.Related {
							if strings.HasPrefix(related.Message, kind+":") && related.Pos.IsValid() {
								present = true
							}
						}
						if !present {
							t.Errorf("%s diagnostic has no structured %s step", function.Name.Name, kind)
						}
					}
					if want.source != "" {
						present := false
						for _, related := range diagnostic.Related {
							if strings.HasPrefix(related.Message, "source: "+want.source+" ") &&
								strings.Contains(related.Message, " as a plain string") {
								present = true
							}
						}
						if !present {
							t.Errorf("%s diagnostic has no source naming %s", function.Name.Name, want.source)
						}
					}
				}
				if !found {
					t.Errorf("%s has no zero diagnostic", function.Name.Name)
				}
			}
		}
	}
}
