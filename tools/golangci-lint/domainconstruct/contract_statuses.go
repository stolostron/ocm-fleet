package domainconstruct

import (
	"go/ast"
	"go/types"
	"iter"
	"maps"
	"slices"
)

type resultGuard struct {
	Result int
	Path   []int
	Reason zeroReason
}

type guardedPayload struct {
	path    []int
	guards  sourceGuards
	dropped zeroReason
}

type sourceGuards [2]sourceGuard

// Copies of a status keep the identity of the result that supplied it.
// Each guarded tuple has at most one presence result and one error result.
type sourceGuard struct {
	call    *ast.CallExpr
	success truth
}

type guardAssignments struct {
	payloads map[*types.Var][]guardedPayload
	statuses map[*types.Var]sourceGuard
}

func (e *sourceEvaluator) assignedGuards(values []ast.Expr, count int, target func(int) ast.Expr, state sourceState) guardAssignments {
	var bindings guardAssignments
	if len(values) == 1 && count >= 2 {
		call, ok := ast.Unparen(values[0]).(*ast.CallExpr)
		if !ok {
			return bindings
		}
		for guard := range e.droppedCallGuards(call) {
			bindings.bindPayloads(e.statusVariable(target(guard.Result)), guardedPayload{path: guard.Path, dropped: guard.Reason})
		}
		payload := e.statusVariable(target(0))
		if payload == nil || !e.declaresPresence(call) {
			return bindings
		}
		presence := sourceGuard{call, notZero}
		guards := sourceGuards{1: presence}
		// Boxing false produces a non-nil interface. Its nilness cannot guard the payload.
		if flag := e.statusVariable(target(1)); flag != nil && types.Identical(flag.Type(), types.Typ[types.Bool]) {
			bindings.bindStatus(flag, presence)
		}
		if count == 3 {
			status := sourceGuard{call, isZero}
			guards[0] = status
			bindings.bindStatus(e.statusVariable(target(2)), status)
		}
		bindings.bindPayloads(payload, guardedPayload{guards: guards})
		return bindings
	}
	if len(values) != count {
		return bindings
	}
	for index, value := range values {
		source, variable := e.statusVariable(value), e.statusVariable(target(index))
		if variable == nil {
			continue
		}
		delete(bindings.payloads, variable)
		delete(bindings.statuses, variable)
		bindings.bindPayloads(variable, e.guardedPayloads(value, state, 0)...)
		if guard, tracked := state.statuses[source]; tracked && types.Identical(source.Type(), variable.Type()) {
			bindings.bindStatus(variable, guard)
		}
	}
	return bindings
}

// A struct literal prefixes each payload's path with its field. Local copies
// retain those paths, and a field read keeps the payloads along its selection.
func (e *sourceEvaluator) guardedPayloads(value ast.Expr, state sourceState, depth int) []guardedPayload {
	if depth > maxSourceDepth {
		return nil
	}
	value = ast.Unparen(value)
	if call, ok := value.(*ast.CallExpr); ok {
		var payloads []guardedPayload
		for guard := range e.droppedCallGuards(call) {
			if guard.Result == 0 {
				payloads = append(payloads, guardedPayload{path: guard.Path, dropped: guard.Reason})
			}
		}
		return payloads
	}
	if _, literal := value.(*ast.CompositeLit); !literal && len(state.guards) == 0 {
		return nil
	}
	if !e.work.take() {
		e.complete = false
		return nil
	}
	info := e.builder.pass.TypesInfo
	switch value := value.(type) {
	case *ast.Ident:
		return state.guards[e.statusVariable(value)]
	case *ast.CompositeLit:
		structure, ok := operandUnderlying(info.TypeOf(value)).(*types.Struct)
		if !ok {
			return nil
		}
		var payloads []guardedPayload
		for index, element := range value.Elts {
			field, expression := e.structLiteralField(structure, index, element)
			if field < 0 {
				continue
			}
			payloads = e.appendFieldPayloads(payloads, field, e.guardedPayloads(expression, state, depth+1))
			if !e.complete {
				return nil
			}
		}
		return payloads
	case *ast.SelectorExpr:
		selection := info.Selections[value]
		if selection == nil || selection.Kind() != types.FieldVal {
			return nil
		}
		path := selection.Index()
		var payloads []guardedPayload
		for _, payload := range e.guardedPayloads(value.X, state, depth+1) {
			if !e.work.take() {
				e.complete = false
				return nil
			}
			switch {
			case pathPrefix(payload.path, path):
				payload.path = payload.path[len(path):]
			case pathPrefix(path, payload.path):
				payload.path = nil // The selected field is part of a guarded value.
			default:
				continue
			}
			payloads = append(payloads, payload)
		}
		return payloads
	}
	return nil
}

func (e *sourceEvaluator) appendFieldPayloads(payloads []guardedPayload, field int, incoming []guardedPayload) []guardedPayload {
	for _, payload := range incoming {
		if !e.work.take() {
			e.complete = false
			break
		}
		if len(payload.path) < maxSourceDepth {
			payload.path = append([]int{field}, payload.path...)
			payloads = append(payloads, payload)
		}
	}
	return payloads
}

func (bindings *guardAssignments) bindPayloads(variable *types.Var, payloads ...guardedPayload) {
	if variable != nil && len(payloads) != 0 {
		if bindings.payloads == nil {
			bindings.payloads = make(map[*types.Var][]guardedPayload)
		}
		bindings.payloads[variable] = append(bindings.payloads[variable], payloads...)
	}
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
			state.guards = make(map[*types.Var][]guardedPayload)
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

// Result obligations follow local copies and the fields that carry their payload.
func (e *sourceEvaluator) recordDroppedGuards(statement *ast.ReturnStmt, state sourceState) {
	results := e.signature.Results()
	if len(statement.Results) == 1 && results.Len() > 1 {
		if call, ok := ast.Unparen(statement.Results[0]).(*ast.CallExpr); ok {
			for guard := range e.droppedCallGuards(call) {
				if guard.dependsOnTypeArgument(results.At(guard.Result).Type()) {
					e.recordDroppedGuard(guard)
				}
			}
			if e.declaresPresence(call) && !e.builder.set.hasPresence(e.object) {
				e.recordDroppedGuard(resultGuard{Reason: reasonUncheckedPresence})
			}
		}
		return
	}
	if len(state.guards) != 0 {
		e.refineGuardFacts(&state)
	}
	for index := range results.Len() {
		var payloads []guardedPayload
		if len(statement.Results) == 0 {
			payloads = state.guards[results.At(index)]
		} else {
			payloads = e.guardedPayloads(statement.Results[index], state, 0)
		}
		for _, payload := range payloads {
			if !e.work.take() {
				e.complete = false
				return
			}
			if payload.dropped != "" {
				guard := resultGuard{Result: index, Path: payload.path, Reason: payload.dropped}
				if guard.dependsOnTypeArgument(results.At(index).Type()) {
					e.recordDroppedGuard(guard)
				}
				continue
			}
			for _, guard := range payload.guards {
				if guard.call == nil || state.guardFacts[guard] == guard.success || e.forwardsGuard(statement, guard, state) {
					continue
				}
				reason := reasonUncheckedError
				if guard.success == notZero {
					reason = reasonUncheckedPresence
				}
				dropped := resultGuard{Result: index, Path: payload.path, Reason: reason}
				if len(payload.path) == 0 || dropped.dependsOnTypeArgument(results.At(index).Type()) {
					e.recordDroppedGuard(dropped)
				}
				break
			}
		}
	}
}

// A concrete payload is checked at the inner call. A dropped guard for a
// type parameter follows the result until its policy can be checked.
func (e *sourceEvaluator) droppedCallGuards(call *ast.CallExpr) iter.Seq[resultGuard] {
	return func(yield func(resultGuard) bool) {
		fact := e.calledSourceContract(call)
		if fact == nil || len(fact.DroppedGuards) == 0 {
			return
		}
		results := e.builder.pass.TypesInfo.TypeOf(call.Fun).Underlying().(*types.Signature).Results()
		for _, guard := range fact.DroppedGuards {
			if !e.work.take() {
				e.complete = false
				return
			}
			if guard.dependsOnTypeArgument(results.At(guard.Result).Type()) && !yield(guard) {
				return
			}
		}
	}
}

func (guard resultGuard) dependsOnTypeArgument(result types.Type) bool {
	payload := projectedType(result, guard.Path)
	if payload == nil {
		return false
	}
	_, parameter := types.Unalias(payload).(*types.TypeParam)
	return parameter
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
	if !slices.ContainsFunc(e.dropped, func(prior resultGuard) bool {
		return prior.Result == guard.Result && prior.Reason == guard.Reason && slices.Equal(prior.Path, guard.Path)
	}) {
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
