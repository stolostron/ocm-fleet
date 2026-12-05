package domainconstruct

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

func (c *zeroChecker) checkResults(results []ssa.Value, point flowPoint, context flowContext, pos token.Pos) {
	success := context.clone()
	var possibleFailure bool
	for _, result := range results {
		if c.errorStatus(result.Type()) {
			if phi, ok := result.(*ssa.Phi); ok && slices.ContainsFunc(phi.Block().Preds, phi.Block().Dominates) &&
				c.valueTruth(result, success, make(map[ssa.Value]bool)) == unknown {
				possibleFailure = true
			}
			if !c.assume(&success, result, isZero) {
				return
			}
			success.statusMayChange = success.statusMayChange || c.deferChangesStatus(result)
		}
	}
	function := point.block.Parent()
	for function.Synthetic == "range-over-func yield" {
		function = function.Parent()
	}
	if object, _ := function.Object().(*types.Func); c.contracts.hasPresence(object) && len(results) >= function.Signature.Results().Len() {
		if !c.assume(&success, results[1], notZero) {
			return
		}
		success.statusMayChange = success.statusMayChange || c.deferChangesStatus(results[1])
	}
	// Status proofs can exhaust their budget before the payload is checked.
	c.resetWork()
	lateWork := workBudget(maxLateOperandWork)
	for index, result := range results {
		if !c.errorStatus(result.Type()) {
			if problem := c.operandProblemWithReserve(result, point, success, &lateWork); problem != nil {
				if possibleFailure {
					problem = problem.uncertain()
				}
				c.report(zeroUse{pos: pos, argument: index}, problem, "return", result)
			}
		}
	}
}

// SSA lowers a return inside an iterator loop into stores to the enclosing
// function's result slots. Check the matching result and guards together, just
// as for an ordinary return, instead of treating its failure payload as a write
// to caller-owned domain state.
func (c *zeroChecker) checkYieldReturn(store *ssa.Store, point flowPoint, context flowContext) bool {
	if store.Parent().Synthetic != "range-over-func yield" || !c.returns[store.Pos()] {
		return false
	}
	// The SSA builder evaluates and converts return operands before emitting
	// the contiguous stores to the enclosing function's result slots.
	if point.index > 0 {
		if previous, ok := point.block.Instrs[point.index-1].(*ssa.Store); ok && previous.Pos() == store.Pos() {
			return true
		}
	}
	var results []ssa.Value
	for _, instruction := range point.block.Instrs[point.index:] {
		result, ok := instruction.(*ssa.Store)
		if !ok || result.Pos() != store.Pos() {
			break
		}
		results = append(results, result.Val)
	}
	c.checkResults(results, point, context, store.Pos())
	return true
}

func returnPositions(files []*ast.File) map[token.Pos]bool {
	positions := make(map[token.Pos]bool)
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			if statement, ok := node.(*ast.ReturnStmt); ok {
				positions[statement.Return] = true
			}
			return true
		})
	}
	return positions
}
