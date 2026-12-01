package domainconstruct_test

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/stolostron/ocm-fleet/tools/golangci-lint/domainconstruct"
)

func TestReturnOperandsAfterExhaustingWork(t *testing.T) {
	var errorStores, unrelatedStores strings.Builder
	for index := range 128 {
		fmt.Fprintf(&errorStores, "statuses[%d] = err\n", 2*index)
	}
	for index := range 4200 {
		fmt.Fprintf(&unrelatedStores, "live[0] = %d\n", index)
	}
	source := fmt.Sprintf(`package returnwork

import "errors"

//domain:constructors NewID
type ID string

func NewID() ID { return ID("valid") }

type payload struct{ ID ID }

func SparseJoin(err error) (payload, error) {
	statuses := make([]error, 256)
	%s
	return payload{}, errors.Join(statuses...) // want "return contains an empty returnwork.ID at path ID"
}

func KnownNonNilJoin() (payload, error) {
	return payload{}, errors.Join(errors.New("failure"))
}

func MultipleResults(live []int) ([]ID, any) {
	first := make([]ID, 1)
	%s
	return first, ID("") // want "return may contain an empty returnwork.ID" "return produces an empty returnwork.ID"
}
`, errorStores.String(), unrelatedStores.String())
	dir, cleanup, err := analysistest.WriteFiles(map[string]string{"returnwork/returnwork.go": source})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	analysistest.Run(t, dir, domainconstruct.ZeroAnalyzer, "returnwork")
}
