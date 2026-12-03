package domainconstruct

import (
	"go/ast"
	"go/types"
	"maps"
	"slices"
)

type resultGuard struct {
	Result int
	Reason zeroReason
}

type sourceGuards [2]sourceGuard

// Copies of a status keep the identity of the result that supplied it.
// Each guarded tuple has at most one presence result and one error result.
type sourceGuard struct {
	call    *ast.CallExpr
	success truth
}

type guardAssignments struct {
	payloads map[*types.Var]sourceGuards
	statuses map[*types.Var]sourceGuard
}

func (e *sourceEvaluator) assignedGuards(values []ast.Expr, count int, target func(int) ast.Expr, state sourceState) guardAssignments {
	var bindings guardAssignments
	if len(values) == 1 && count >= 2 {
		call, ok := ast.Unparen(values[0]).(*ast.CallExpr)
		payload := e.statusVariable(target(0))
		if !ok || payload == nil || !e.declaresPresence(call) {
			return bindings
		}
		presence := sourceGuard{call, notZero}
		guards := sourceGuards{1: presence}
		bindings.bindStatus(e.statusVariable(target(1)), presence)
		if count == 3 {
			status := sourceGuard{call, isZero}
			guards[0] = status
			bindings.bindStatus(e.statusVariable(target(2)), status)
		}
		bindings.payloads = map[*types.Var]sourceGuards{payload: guards}
		return bindings
	}
	if len(values) != count || len(state.guards) == 0 {
		return bindings
	}
	for index, value := range values {
		source, variable := e.statusVariable(value), e.statusVariable(target(index))
		if variable == nil {
			continue
		}
		delete(bindings.payloads, variable)
		delete(bindings.statuses, variable)
		if guards, tracked := state.guards[source]; tracked {
			if bindings.payloads == nil {
				bindings.payloads = make(map[*types.Var]sourceGuards)
			}
			bindings.payloads[variable] = guards
		}
		if guard, tracked := state.statuses[source]; tracked && types.Identical(source.Type(), variable.Type()) {
			bindings.bindStatus(variable, guard)
		}
	}
	return bindings
}

func (bindings *guardAssignments) bindStatus(variable *types.Var, guard sourceGuard) {
	if variable != nil {
		if bindings.statuses == nil {
			bindings.statuses = make(map[*types.Var]sourceGuard)
		}
		bindings.statuses[variable] = guard
	}
}

func (state *sourceState) bindGuards(bindings guardAssignments) {
	if len(bindings.payloads) != 0 {
		if state.guards == nil {
			state.guards = make(map[*types.Var]sourceGuards)
		}
		maps.Copy(state.guards, bindings.payloads)
	}
	if len(bindings.statuses) != 0 {
		if state.statuses == nil {
			state.statuses = make(map[*types.Var]sourceGuard)
		}
		maps.Copy(state.statuses, bindings.statuses)
	}
}

// A guard constrains every unchanged copy. Its result remains known after a
// variable is assigned another value.
func (e *sourceEvaluator) refineGuardFacts(state *sourceState) {
	for variable, guard := range state.statuses {
		if !e.work.take() {
			e.complete = false
			return
		}
		if value := state.errors[variable]; value != unknown {
			if state.guardFacts == nil {
				state.guardFacts = make(map[sourceGuard]truth)
			}
			state.guardFacts[guard] = value
		}
	}
	if len(state.guardFacts) == 0 {
		return
	}
	for variable, guard := range state.statuses {
		if value := state.guardFacts[guard]; value != unknown {
			state.errors[variable] = value
		}
	}
}

// Result obligations follow direct returns and local copies. Returning a
// payload inside a new aggregate currently loses its status association.
func (e *sourceEvaluator) recordDroppedGuards(statement *ast.ReturnStmt, state sourceState) {
	results := e.signature.Results()
	if len(statement.Results) == 1 {
		if call, ok := ast.Unparen(statement.Results[0]).(*ast.CallExpr); ok {
			if fact := e.calledSourceContract(call); fact != nil {
				for _, guard := range fact.DroppedGuards {
					// A concrete inner result is checked at that call. A type
					// parameter acquires its policy at the outer instantiation.
					if _, generic := types.Unalias(results.At(guard.Result).Type()).(*types.TypeParam); generic {
						e.recordDroppedGuard(guard)
					}
				}
			}
			if results.Len() > 1 && e.declaresPresence(call) && !e.builder.set.hasPresence(e.object) {
				e.recordDroppedGuard(resultGuard{0, reasonUncheckedPresence})
			}
		}
		if results.Len() > 1 {
			return
		}
	}
	if len(state.guards) == 0 {
		return
	}
	e.refineGuardFacts(&state)
	for index := range results.Len() {
		variable := e.returnedStatusVariable(statement, index)
		for _, guard := range state.guards[variable] {
			if guard.call == nil || state.guardFacts[guard] == guard.success || e.forwardsGuard(statement, guard, state) {
				continue
			}
			reason := reasonUncheckedError
			if guard.success == notZero {
				reason = reasonUncheckedPresence
			}
			e.recordDroppedGuard(resultGuard{index, reason})
			break
		}
	}
}

func (e *sourceEvaluator) forwardsGuard(statement *ast.ReturnStmt, guard sourceGuard, state sourceState) bool {
	if guard.success == notZero {
		return e.builder.set.hasPresence(e.object) && state.statuses[e.returnedStatusVariable(statement, 1)] == guard
	}
	for index := range e.signature.Results().Len() {
		if isErrorType(e.signature.Results().At(index).Type()) && state.statuses[e.returnedStatusVariable(statement, index)] == guard {
			return true
		}
	}
	return false
}

func (e *sourceEvaluator) returnedStatusVariable(statement *ast.ReturnStmt, index int) *types.Var {
	if len(statement.Results) == 0 {
		return e.signature.Results().At(index)
	}
	return e.statusVariable(statement.Results[index])
}

func (e *sourceEvaluator) recordDroppedGuard(guard resultGuard) {
	if !slices.Contains(e.dropped, guard) {
		e.dropped = append(e.dropped, guard)
	}
}

func (e *sourceEvaluator) declaresPresence(call *ast.CallExpr) bool {
	function, _ := expressionObject(e.builder.pass.TypesInfo, call.Fun).(*types.Func)
	return e.builder.set.hasPresence(function)
}

func (e *sourceEvaluator) statusVariable(expression ast.Expr) *types.Var {
	if identifier, ok := ast.Unparen(expression).(*ast.Ident); ok && identifier.Name != "_" {
		variable, _ := e.builder.pass.TypesInfo.ObjectOf(identifier).(*types.Var)
		return variable
	}
	return nil
}
