package domainconstruct

import (
	"fmt"
	"go/types"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
	"golang.org/x/tools/go/ssa"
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
	return payload{}, errors.Join(statuses...) // want "return may contain an empty returnwork.ID at path ID"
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
	analysistest.Run(t, dir, ZeroAnalyzer, "returnwork")
}

func TestReturnPayloadAfterStatusConsumesBudget(t *testing.T) {
	c, returned := returnWorkFixture(t)
	point := instructionPoint(returned)
	context := c.contextAt(point.block)
	work := workBudget(1)
	c.work = &work

	success := context.clone()
	if !c.assume(&success, returned.Results[1], isZero) || !work.exhausted() {
		t.Fatal("the status must consume the initial budget and leave success possible")
	}

	work = 1
	var findings []analysis.Diagnostic
	c.pass.Report = func(finding analysis.Diagnostic) {
		findings = append(findings, finding)
	}
	c.checkResults(returned.Results, point, context, returned.Pos())
	if len(findings) != 1 || !strings.Contains(findings[0].Message, "return may produce an empty flow.ID") {
		t.Fatalf("findings after the status proof = %+v, want the boxed zero payload", findings)
	}
	if work.exhausted() {
		t.Error("the status proof left the main payload budget exhausted")
	}
}

func TestLaterReturnOperandUsesReserve(t *testing.T) {
	c, returned := returnWorkFixture(t)
	point := instructionPoint(returned)
	context := c.contextAt(point.block)
	var exhausted workBudget
	c.work = &exhausted
	const limit workBudget = 8
	reserve := limit

	problem := c.operandProblemWithReserve(returned.Results[0], point, context, &reserve)
	if problem == nil || problem.possible || problem.name != "flow.ID" {
		t.Errorf("late operand problem = %+v, want a known zero through boxing", problem)
	}
	if reserve >= limit || c.work != &exhausted || !exhausted.exhausted() {
		t.Errorf("reserve = %d, original budget = %d, want reserve charged and original restored", reserve, exhausted)
	}
}

func TestReturnOperandExhaustingMainBudgetUsesReserve(t *testing.T) {
	c, returned := returnWorkFixture(t)
	point := instructionPoint(returned)
	context := c.contextAt(point.block)
	work := workBudget(1)
	c.work = &work
	const limit workBudget = 8
	reserve := limit

	problem := c.operandProblemWithReserve(returned.Results[0], point, context, &reserve)
	if problem == nil || problem.possible || problem.name != "flow.ID" {
		t.Errorf("boxed operand problem = %+v, want a known zero after retry", problem)
	}
	if reserve >= limit || c.work != &work || !work.exhausted() {
		t.Errorf("reserve = %d, original budget = %d, want reserve charged and original exhausted", reserve, work)
	}
}

func returnWorkFixture(t *testing.T) (*zeroChecker, *ssa.Return) {
	t.Helper()
	function := buildFlowFunction(t, `package flow

type ID string

func run(status error) (any, error) { return any(ID("")), status }
`)
	c := newFlowChecker(function)
	object := function.Pkg.Pkg.Scope().Lookup("ID").(*types.TypeName)
	c.policies = policySet{object: {name: "flow.ID", typ: object.Type(), fact: &constructionFact{Constructors: []string{"NewID"}}}}
	c.reported = make(map[zeroReport]bool)
	block := function.Blocks[0]
	return c, block.Instrs[len(block.Instrs)-1].(*ssa.Return)
}
