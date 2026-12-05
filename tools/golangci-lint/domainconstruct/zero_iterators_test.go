package domainconstruct

import (
	"testing"

	"golang.org/x/tools/go/ssa"
)

func TestIteratorPairingStopsAtFirstDominatingWrite(t *testing.T) {
	function := buildFlowFunction(t, `package flow
func run(target *string, flag *bool) {
  *target = "first"
  *target = "second"
  *flag = true
}`)
	block := function.Blocks[0]
	var stores []*ssa.Store
	for _, instruction := range block.Instrs {
		if store, ok := instruction.(*ssa.Store); ok {
			stores = append(stores, store)
		}
	}
	if len(stores) != 3 {
		t.Fatalf("fixture has %d stores, want three", len(stores))
	}

	// The budget permits comparing just one write with the flag store.
	budget := workBudget(1 + 2*len(block.Instrs))
	c := &zeroChecker{work: &budget}
	if !c.hasDominatingIteratorWrite(stores[:2], stores[2]) {
		t.Error("the first dominating write should establish pairing within the budget")
	}
	budget = 0
	if c.hasDominatingIteratorWrite(stores[:2], stores[2]) {
		t.Error("pairing should require available work")
	}
}
