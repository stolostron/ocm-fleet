package domainconstruct_test

import (
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/stolostron/ocm-fleet/tools/golangci-lint/domainconstruct"
)

func TestConstruction(t *testing.T) {
	results := analysistest.Run(t, analysistest.TestData(), domainconstruct.Analyzer,
		"values", "client", "badpolicy", "protection")
	for _, result := range results {
		for _, finding := range result.Diagnostics {
			if (finding.Category == "domainconstruct.constructor-bypass" || finding.Category == "domainconstruct.invalid-policy") &&
				!strings.Contains(finding.Message, "| rule: "+finding.Category+"; certainty: known;") {
				t.Errorf("construction and policy violations must have known certainty: %s", finding.Message)
			}
		}
	}
}

func TestTerminatedBranchWithTrailingEmptyStatement(t *testing.T) {
	source := `package alias

//domain:constructors NewRecord
type Record struct{ items []int } // want Record:"requires constructors"

func NewRecord() Record { return Record{items: []int{1}} }

func WriteAfterBranch(record Record, stop bool) {
	items := []int{1}
	if stop {
		items = record.items
		return; ;
	}
	items[0] = 7
}
`
	dir, cleanup, err := analysistest.WriteFiles(map[string]string{"alias/alias.go": source})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	analysistest.Run(t, dir, domainconstruct.Analyzer, "alias")
}
