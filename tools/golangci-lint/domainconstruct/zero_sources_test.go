package domainconstruct

import (
	"go/types"
	"testing"

	"golang.org/x/tools/go/ssa"
)

func TestSliceChoiceViewSharesWorkBudget(t *testing.T) {
	function := buildFlowFunction(t, `package flow
func choose(first, second []string, useFirst bool) []string {
	if useFirst { return make([]string, len(first)) }
	return make([]string, len(second))
}
func run(flag bool) []string {
	values := make([]string, 3)
	values = choose(values, values, flag)
	values = choose(values, values, flag)
	values = choose(values, values, flag)
	values = choose(values, values, flag)
	values = choose(values, values, flag)
	values = choose(values, values, flag)
	values = choose(values, values, flag)
	return choose(values, values, flag)
}`)
	callee := function.Pkg.Func("choose").Object().(*types.Func)
	checker := newFlowChecker(function)
	checker.contracts.functions = map[*types.Func]*functionContract{callee: {
		Sources: []resultSource{{Result: 0, Value: valueSource{Kind: sourceChoice, Values: []valueSource{
			{Kind: sourceSlice, Length: sourceLength{Constant: -1, Parameter: 0, FromLen: true}},
			{Kind: sourceSlice, Length: sourceLength{Constant: -1, Parameter: 1, FromLen: true}},
		}}}},
	}}
	exit := function.Blocks[len(function.Blocks)-1]
	result := exit.Instrs[len(exit.Instrs)-1].(*ssa.Return).Results[0]
	work := workBudget(maxFlowWork)
	checker.work = &work
	if view, known := checker.collectionOf(result); !known || view.guaranteedSize() != 3 || view.size() != 3 {
		t.Fatalf("complete search lost the exact length: %+v (known %t)", view, known)
	}
	work = 48
	view, known := checker.collectionOf(result)
	if !work.exhausted() {
		t.Fatalf("fixture did not exhaust the work budget (remaining %d)", work)
	}
	if known {
		upper, lower := view.size(), view.guaranteedSize()
		if upper >= 0 && upper < 3 || lower > 3 {
			t.Errorf("bounded search gave range [%d, %d] for a three-element slice", lower, upper)
		}
	}
}

func TestSliceChoiceRequiresAgreementOnLengthBase(t *testing.T) {
	function := buildFlowFunction(t, `package flow
func choose(first, second []string) []string { return first }
func run(n int) {
	base := make([]string, 2)
	_ = choose(base[1:n], base[:n])
}`)
	for _, block := range function.Blocks {
		for _, instruction := range block.Instrs {
			call, ok := instruction.(*ssa.Call)
			if !ok {
				continue
			}
			choice := valueSource{Kind: sourceChoice, Values: []valueSource{
				{Kind: sourceSlice, Length: sourceLength{Constant: -1, Parameter: 0, FromLen: true}},
				{Kind: sourceSlice, Length: sourceLength{Constant: -1, Parameter: 1, FromLen: true}},
			}}
			checker := newFlowChecker(function)
			slice := call.Type().(*types.Slice)
			first, firstKnown := checker.sliceSourceView(choice.Values[0], call, call, slice, flowContext{})
			second, secondKnown := checker.sliceSourceView(choice.Values[1], call, call, slice, flowContext{})
			if !firstKnown || !secondKnown || !sameLength(first.length, second.length) || first.lengthBase == second.lengthBase {
				t.Fatalf("expected the same length expression at different bases, got %+v and %+v", first, second)
			}
			view, known := checker.sliceSourceView(choice, call, call, slice, flowContext{})
			if !known || view.size() != 2 || view.guaranteedSize() != 0 || view.length != nil {
				t.Errorf("merged view = %+v, want capacity-derived bounds [0, 2] without an exact length", view)
			}
			return
		}
	}
	t.Fatal("missing choice call")
}
