package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"reflect"
	"slices"
)

// Source summaries preserve the origin of generic results until the caller
// supplies concrete type arguments. They describe construction, not validation.
type sourceKind uint8

const maxSourceDepth = 8

const (
	sourceUnknown sourceKind = iota
	sourceZero
	sourceParameter
	sourcePointer
	sourceSlice
	sourceFields
	sourceChoice
	sourceConversion
)

type resultSource struct {
	Result int
	Value  valueSource
}

type valueSource struct {
	Kind             sourceKind
	Parameter        int // -1 is the receiver.
	Path             []int
	Values           []valueSource
	Length           sourceLength
	ZeroKind         constant.Kind
	ConstructionType int // One-based function type parameter of a conversion or literal target.
	PreservesFields  bool
	PointerMayAlias  bool // A projected pointee of a borrowed argument.
}

type sourceLength struct {
	Constant  int64 // -1 is unknown.
	Parameter int   // -1 means there is no parameter.
	FromLen   bool
}

type sourceState struct {
	values     map[*types.Var]valueSource
	errors     nilnessEnv
	failures   map[*types.Var]failedBinding
	guards     map[*types.Var][]guardedPayload
	statuses   map[*types.Var]sourceGuard
	guardFacts map[sourceGuard]truth
}

type failedBinding struct {
	status *types.Var
	value  valueSource
}

func (state sourceState) clone() sourceState {
	return sourceState{
		values: maps.Clone(state.values), errors: maps.Clone(state.errors), failures: maps.Clone(state.failures),
		guards: maps.Clone(state.guards), statuses: maps.Clone(state.statuses), guardFacts: maps.Clone(state.guardFacts),
	}
}

func (state sourceState) boundValue(variable *types.Var) valueSource {
	if failure, tracked := state.failures[variable]; tracked && state.errors[failure.status] == notZero {
		return failure.value
	}
	return state.values[variable]
}

type sourceEvaluator struct {
	builder       *contractBuilder
	object        *types.Func
	signature     *types.Signature
	returns       []sourceReturn
	dropped       []resultGuard
	constructions []valueSource
	complete      bool
	work          workBudget
}

type sourceReturn struct {
	values     []valueSource
	successful bool
	mayFail    bool
}

type sourceSummary struct {
	successful, failed []resultSource
	dropped            []resultGuard
	absentOnError      []int
	zeroOnError        []int
	constructions      []valueSource
}

func (summary sourceSummary) empty() bool {
	return len(summary.successful)+len(summary.failed)+len(summary.dropped)+len(summary.absentOnError)+len(summary.zeroOnError)+len(summary.constructions) == 0
}

func (b *contractBuilder) inferSources(object *types.Func, declaration *ast.FuncDecl) sourceSummary {
	signature := object.Type().(*types.Signature)
	generic := signature.TypeParams().Len() != 0 || signature.RecvTypeParams().Len() != 0
	hasErrorResult := errorResult(signature) >= 0
	scalarPayload := false
	if !generic {
		optionalResult := false
		if hasErrorResult {
			for result := range signature.Results().Variables() {
				if optionalPayload(result.Type()) != nil {
					optionalResult = true
					break
				}
			}
		}
		if hasErrorResult && signature.Results().Len() == 2 && errorResult(signature) == 1 {
			t := types.Unalias(signature.Results().At(0).Type())
			_, named := t.(*types.Named)
			_, basic := t.Underlying().(*types.Basic)
			scalarPayload = named && basic && containsLiteralZeroReturn(b.pass.TypesInfo, declaration.Body)
		}
		if !optionalResult && !scalarPayload {
			return sourceSummary{}
		}
	}
	e := sourceEvaluator{builder: b, object: object, signature: signature, complete: true, work: maxInferenceWork}
	state := sourceState{values: make(map[*types.Var]valueSource), errors: make(nilnessEnv)}
	for index := range signature.Params().Len() {
		state.values[signature.Params().At(index)] = valueSource{Kind: sourceParameter, Parameter: index}
	}
	if receiver := signature.Recv(); receiver != nil {
		state.values[receiver] = valueSource{Kind: sourceParameter, Parameter: -1}
	}
	for result := range signature.Results().Variables() {
		state.values[result] = implicitZeroSource(result.Type())
		state.errors[result] = isZero
	}
	remaining := e.block(declaration.Body.List, []sourceState{state})
	constructions := sourceSummary{constructions: e.constructions}
	if !e.complete || len(remaining) != 0 || len(e.returns) == 0 {
		return constructions
	}
	summary := constructions
	summary.dropped = e.dropped
	for index := range signature.Results().Len() {
		if hasErrorResult && optionalPayload(signature.Results().At(index).Type()) != nil && e.optionalAbsentOnError(index) {
			summary.absentOnError = append(summary.absentOnError, index)
		}
		if !generic {
			if scalarPayload && index == 0 && e.returnsZeroOnError(index) {
				summary.zeroOnError = append(summary.zeroOnError, index)
			}
			continue
		}
		errorSlot := isErrorType(signature.Results().At(index).Type())
		var accepted, rejected []valueSource
		for _, returned := range e.returns {
			// Count the expanded shape even when source subtrees share slices.
			// Fact comparison and export consume the expanded representation.
			value := returned.values[index]
			if !sourceFits(value, 0, &e.work) {
				return constructions
			}
			if returned.successful && !errorSlot {
				accepted = append(accepted, value)
			} else if value.hasConstruction() || !errorSlot && hasErrorResult && value.hasZeroSource() {
				// A wrapper can expose a zero on failure by discarding the error.
				// A boxed error can itself contain an explicit construction.
				rejected = append(rejected, value)
			}
		}
		var complete bool
		summary.successful, complete = recordResultSource(summary.successful, index, accepted, &e.work)
		if !complete {
			return constructions
		}
		summary.failed, complete = recordResultSource(summary.failed, index, rejected, &e.work)
		if !complete {
			return constructions
		}
	}
	return summary
}

// Screen concrete scalar factories before doing bounded source inference.
func containsLiteralZeroReturn(info *types.Info, body *ast.BlockStmt) bool {
	work := workBudget(maxInferenceWork)
	for node := range ast.Preorder(body) {
		if !work.take() {
			return false
		}
		if statement, ok := node.(*ast.ReturnStmt); ok && len(statement.Results) == 2 &&
			zeroLiteral(info.Types[statement.Results[0]].Value) {
			return true
		}
	}
	return false
}

func (e *sourceEvaluator) returnsZeroOnError(index int) bool {
	failed := false
	for _, result := range e.returns {
		if result.mayFail {
			failed = true
			if result.values[index].Kind != sourceZero {
				return false
			}
		}
	}
	return failed
}

func (e *sourceEvaluator) optionalAbsentOnError(index int) bool {
	failed := false
	for _, result := range e.returns {
		if !result.mayFail {
			continue
		}
		failed = true
		value := result.values[index]
		// The shared Optional's zero and an unset presence field are inert.
		if value.Kind != sourceZero && (value.Kind != sourceFields || len(value.Values) != 2 || value.Values[1].Kind != sourceZero) {
			return false
		}
	}
	return failed
}

func recordResultSource(results []resultSource, index int, alternatives []valueSource, work *workBudget) ([]resultSource, bool) {
	if len(alternatives) == 0 {
		return results, true
	}
	value := combineSources(alternatives)
	if value.Kind == sourceChoice && !sourceFits(value, 0, work) {
		return nil, false
	}
	if value.Kind != sourceUnknown {
		results = append(results, resultSource{index, value})
	}
	return results, true
}

func (source valueSource) hasZeroSource() bool {
	switch source.Kind {
	case sourceZero:
		return true
	case sourceFields, sourceChoice:
		return slices.ContainsFunc(source.Values, valueSource.hasZeroSource)
	default:
		return false
	}
}

func (source valueSource) hasConstruction() bool {
	if source.Kind == sourceConversion || source.ConstructionType != 0 {
		return true
	}
	for _, child := range source.Values {
		if child.hasConstruction() {
			return true
		}
	}
	return false
}

func (e *sourceEvaluator) block(statements []ast.Stmt, states []sourceState) []sourceState {
	for _, statement := range statements {
		var next []sourceState
		for _, state := range states {
			next = append(next, e.statement(statement, state)...)
		}
		states = next
		if !e.complete || len(states) == 0 {
			break
		}
		if len(states) > 32 {
			e.complete = false
			break
		}
	}
	return states
}

func (e *sourceEvaluator) statement(statement ast.Stmt, state sourceState) []sourceState {
	// Captures and address escapes can modify an apparent source indirectly.
	ast.Inspect(statement, func(node ast.Node) bool {
		if node != nil && (!e.complete || !e.work.take()) {
			e.complete = false
			return false
		}
		if _, closure := node.(*ast.FuncLit); closure {
			e.complete = false
		}
		if unary, ok := node.(*ast.UnaryExpr); ok && unary.Op == token.AND {
			if _, variable := expressionObject(e.builder.pass.TypesInfo, unary.X).(*types.Var); variable {
				e.complete = false
			}
		}
		if selector, ok := node.(*ast.SelectorExpr); ok && implicitlyAddressedVariable(e.builder.pass.TypesInfo, selector) != nil {
			e.complete = false
		}
		return true
	})
	if !e.complete {
		return nil
	}
	nilness := nilnessEvaluator{builder: e.builder, complete: true, work: &e.work}
	switch statement := statement.(type) {
	case *ast.ReturnStmt:
		e.recordReturn(statement, state, &nilness)
		e.complete = e.complete && nilness.complete
		return nil
	case *ast.BlockStmt:
		return e.block(statement.List, []sourceState{state})
	case *ast.IfStmt:
		if statement.Init != nil {
			states := e.statement(statement.Init, state)
			if len(states) != 1 {
				e.complete = false
				return nil
			}
			state = states[0]
		}
		e.evaluateCondition(statement.Cond, state, &nilness)
		condition := nilness.condition(statement.Cond, state.errors)
		var next []sourceState
		if condition != isZero {
			branch := state.clone()
			nilness.refine(statement.Cond, notZero, branch.errors)
			e.refineGuardFacts(&branch)
			next = append(next, e.block(statement.Body.List, []sourceState{branch})...)
		}
		if condition != notZero {
			branch := state.clone()
			nilness.refine(statement.Cond, isZero, branch.errors)
			e.refineGuardFacts(&branch)
			if statement.Else != nil {
				next = append(next, e.statement(statement.Else, branch)...)
			} else {
				next = append(next, branch)
			}
		}
		return next
	case *ast.AssignStmt:
		if e.assignLocalField(statement, &state) {
			break
		}
		targetAt := func(index int) ast.Expr { return statement.Lhs[index] }
		guards := e.assignedGuards(statement.Rhs, len(statement.Lhs), targetAt, state)
		bound, failure := e.callWithBoundError(statement.Rhs, len(statement.Lhs), targetAt, state)
		values := make([]valueSource, len(statement.Lhs))
		for index := range values {
			values[index], _ = e.assignedSource(statement.Rhs, len(values), index, bound, failure, state)
		}
		for index, target := range statement.Lhs {
			identifier, ok := ast.Unparen(target).(*ast.Ident)
			variable, variableOK := expressionObject(e.builder.pass.TypesInfo, target).(*types.Var)
			if !ok || !variableOK || variable.Pkg() != nil && variable.Parent() == variable.Pkg().Scope() {
				if !ok || identifier.Name != "_" {
					e.complete = false
				}
				continue
			}
			e.forgetFailureOnAssignment(variable, state)
			delete(state.guards, variable)
			delete(state.statuses, variable)
			if statement.Tok == token.DEFINE || statement.Tok == token.ASSIGN {
				state.values[variable] = values[index]
			} else {
				delete(state.values, variable)
			}
		}
		nilness.statement(statement, state.errors)
		e.complete = e.complete && nilness.complete
		e.trackFailure(&state, statement.Lhs[0], failure)
		state.bindGuards(guards)
	case *ast.DeclStmt:
		declaration, ok := statement.Decl.(*ast.GenDecl)
		if !ok || declaration.Tok != token.VAR {
			e.complete = false
			break
		}
		for _, spec := range declaration.Specs {
			spec := spec.(*ast.ValueSpec)
			guards := e.assignedGuards(spec.Values, len(spec.Names), func(index int) ast.Expr { return spec.Names[index] }, state)
			bound, failure := e.callWithBoundError(spec.Values, len(spec.Names), func(index int) ast.Expr {
				return spec.Names[index]
			}, state)
			for index, name := range spec.Names {
				variable := e.builder.pass.TypesInfo.Defs[name].(*types.Var)
				value := implicitZeroSource(variable.Type())
				if len(spec.Values) != 0 {
					var supported bool
					value, supported = e.assignedSource(spec.Values, len(spec.Names), index, bound, failure, state)
					e.complete = e.complete && supported
				}
				state.values[variable] = value
			}
			e.trackFailure(&state, spec.Names[0], failure)
			state.bindGuards(guards)
		}
		nilness.statement(statement, state.errors)
		e.complete = e.complete && nilness.complete
	case *ast.ExprStmt:
		e.expression(statement.X, state)
		if call, ok := ast.Unparen(statement.X).(*ast.CallExpr); ok {
			if builtin, ok := expressionObject(e.builder.pass.TypesInfo, call.Fun).(*types.Builtin); ok && builtin.Name() == "panic" {
				return nil
			}
		}
	case *ast.SendStmt:
		e.expression(statement.Value, state)
	case *ast.EmptyStmt:
	default:
		e.complete = false
	}
	return []sourceState{state}
}

// A comparison produces no tracked payload, but its evaluated operands may
// construct one. Traverse short-circuit operands with the facts at that edge.
func (e *sourceEvaluator) evaluateCondition(expression ast.Expr, state sourceState, nilness *nilnessEvaluator) {
	if !e.complete || !e.work.take() {
		e.complete = false
		return
	}
	switch expression := ast.Unparen(expression).(type) {
	case *ast.BinaryExpr:
		e.evaluateCondition(expression.X, state, nilness)
		if expression.Op == token.LAND || expression.Op == token.LOR {
			required := notZero
			if expression.Op == token.LOR {
				required = isZero
			}
			left := nilness.condition(expression.X, state.errors)
			if left == opposite(required) {
				return
			}
			right := state.clone()
			nilness.refine(expression.X, required, right.errors)
			e.evaluateCondition(expression.Y, right, nilness)
			for variable, prior := range state.values {
				written := right.values[variable]
				if left == required {
					state.values[variable] = written
				} else if !reflect.DeepEqual(prior, written) {
					delete(state.values, variable)
				}
			}
			return
		}
		e.evaluateCondition(expression.Y, state, nilness)
	case *ast.UnaryExpr:
		e.evaluateCondition(expression.X, state, nilness)
	default:
		e.expression(expression, state)
	}
}

// Retain the source of a by-value local struct as its direct fields are
// initialized or replaced. The enclosing source walk excludes address escapes.
func (e *sourceEvaluator) assignLocalField(statement *ast.AssignStmt, state *sourceState) bool {
	if statement.Tok != token.ASSIGN || len(statement.Lhs) != 1 || len(statement.Rhs) != 1 {
		return false
	}
	target, ok := ast.Unparen(statement.Lhs[0]).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	selection := e.builder.pass.TypesInfo.Selections[target]
	if selection == nil || selection.Kind() != types.FieldVal || selection.Indirect() || len(selection.Index()) != 1 {
		return false
	}
	variable := e.statusVariable(target.X)
	if variable == nil || packageVariable(variable) {
		return false
	}
	shape, structured := variable.Type().Underlying().(*types.Struct)
	source := state.values[variable]
	if !structured || state.failures[variable].status != nil || source.Kind != sourceZero && source.Kind != sourceFields {
		return false
	}
	if !e.work.charge(shape.NumFields()) {
		e.complete = false
		return true
	}
	if source.Kind == sourceZero {
		source = valueSource{Kind: sourceFields, Values: make([]valueSource, shape.NumFields())}
		for index := range shape.NumFields() {
			source.Values[index] = implicitZeroSource(shape.Field(index).Type())
		}
	} else {
		if len(source.Values) != shape.NumFields() {
			return false
		}
		source.Values = slices.Clone(source.Values)
	}
	index := selection.Index()[0]
	expression := statement.Rhs[0]
	incoming := e.guardedPayloads(expression, *state, 0)
	source.Values[index] = e.expression(expression, *state)
	state.values[variable] = source
	delete(state.errors, variable)
	delete(state.statuses, variable)
	var payloads []guardedPayload
	for _, payload := range state.guards[variable] {
		if len(payload.path) == 0 || payload.path[0] != index {
			payloads = append(payloads, payload)
		}
	}
	payloads = e.appendFieldPayloads(payloads, index, incoming)
	if len(payloads) == 0 {
		delete(state.guards, variable)
	} else {
		if state.guards == nil {
			state.guards = make(map[*types.Var][]guardedPayload)
		}
		state.guards[variable] = payloads
	}
	return true
}

func (e *sourceEvaluator) assignedSource(expressions []ast.Expr, count, index int, bound *ast.CallExpr, failure failedBinding, state sourceState) (valueSource, bool) {
	switch {
	case len(expressions) == count:
		return e.expression(expressions[index], state), true
	case bound != nil:
		return e.boundCallSource(bound, index, state, failure.status == nil), true
	case len(expressions) == 1:
		if call, ok := ast.Unparen(expressions[0]).(*ast.CallExpr); ok {
			return e.call(call, index, state), true
		}
	}
	return valueSource{}, false
}

// Bind the error of a tuple call when it is discarded or stored alongside a
// single value with a known failure source.
// Declared presence calls keep their independent result guards separately.
func (e *sourceEvaluator) callWithBoundError(values []ast.Expr, bindings int, target func(int) ast.Expr, state sourceState) (*ast.CallExpr, failedBinding) {
	if len(values) != 1 || bindings < 2 {
		return nil, failedBinding{}
	}
	call, ok := ast.Unparen(values[0]).(*ast.CallExpr)
	if !ok {
		return nil, failedBinding{}
	}
	info := e.builder.pass.TypesInfo
	function, _ := expressionObject(info, call.Fun).(*types.Func)
	if e.builder.set.hasPresence(function) {
		return nil, failedBinding{}
	}
	signature, ok := info.TypeOf(call.Fun).Underlying().(*types.Signature)
	if !ok {
		return nil, failedBinding{}
	}
	statusIndex := errorResult(signature)
	if statusIndex < 0 || statusIndex >= bindings {
		return nil, failedBinding{}
	}
	statusName, ok := ast.Unparen(target(statusIndex)).(*ast.Ident)
	if !ok {
		return nil, failedBinding{}
	}
	if statusName.Name == "_" {
		return call, failedBinding{}
	}
	status, _ := info.ObjectOf(statusName).(*types.Var)
	if bindings != 2 || statusIndex != 1 || status == nil || !isBuiltinError(status.Type()) {
		return nil, failedBinding{}
	}
	payload, ok := ast.Unparen(target(0)).(*ast.Ident)
	if !ok || payload.Name == "_" || info.ObjectOf(payload) == status {
		return nil, failedBinding{}
	}
	if failure := e.inferredSource(call, 0, state, true); failure.Kind != sourceUnknown {
		return call, failedBinding{status, failure}
	}
	return nil, failedBinding{}
}

func (e *sourceEvaluator) boundCallSource(call *ast.CallExpr, result int, state sourceState, discarded bool) valueSource {
	success := e.call(call, result, state)
	if !discarded {
		return success
	}
	failure := e.inferredSource(call, result, state, true)
	if failure.Kind == sourceUnknown {
		return success
	}
	return combineSources([]valueSource{success, failure})
}

func (e *sourceEvaluator) trackFailure(state *sourceState, target ast.Expr, failure failedBinding) {
	if failure.status == nil {
		return
	}
	if variable, ok := expressionObject(e.builder.pass.TypesInfo, target).(*types.Var); ok {
		if state.failures == nil {
			state.failures = make(map[*types.Var]failedBinding)
		}
		state.failures[variable] = failure
	}
}

func (e *sourceEvaluator) forgetFailureOnAssignment(variable *types.Var, state sourceState) {
	delete(state.failures, variable)
	for payload, failure := range state.failures {
		if !e.work.take() {
			e.complete = false
			return
		}
		if failure.status != variable {
			continue
		}
		// A replacement error says nothing about the earlier call. Retain
		// whichever results were possible before replacing the status.
		switch state.errors[variable] {
		case isZero:
			// The successful result is already stored.
		case notZero:
			state.values[payload] = failure.value
		default:
			state.values[payload] = combineSources([]valueSource{state.values[payload], failure.value})
		}
		delete(state.failures, payload)
	}
}

func (e *sourceEvaluator) recordReturn(statement *ast.ReturnStmt, state sourceState, nilness *nilnessEvaluator) {
	results := e.signature.Results()
	returned := sourceReturn{values: make([]valueSource, results.Len()), successful: true}
	var forwarded []valueSource
	for index := range results.Len() {
		result := results.At(index)
		presence := index == 1 && e.builder.set.hasPresence(e.object)
		status := presence || isErrorType(result.Type())
		actual := unknown
		var call *ast.CallExpr
		var variable *types.Var
		callResult := 0
		switch {
		case len(statement.Results) == 0:
			variable = result
			returned.values[index] = state.boundValue(result)
			actual = state.errors[result]
		case len(statement.Results) == results.Len():
			expression := statement.Results[index]
			returned.values[index] = e.expression(expression, state)
			if status {
				actual = nilness.converted(expression, result.Type(), state.errors)
			} else {
				switch expression := ast.Unparen(expression).(type) {
				case *ast.CallExpr:
					call = expression
				case *ast.Ident:
					if len(state.failures) != 0 {
						variable, _ = e.builder.pass.TypesInfo.ObjectOf(expression).(*types.Var)
					}
				}
			}
		default:
			if spread, ok := ast.Unparen(statement.Results[0]).(*ast.CallExpr); ok {
				returned.values[index] = e.call(spread, index, state)
				switch {
				case presence:
					if returned.values[index].Kind == sourceZero {
						actual = isZero
					}
				case status:
					operand := e.builder.pass.TypesInfo.TypeOf(spread).(*types.Tuple).At(index).Type()
					actual = nilness.convertedResult(spread, index, operand, result.Type(), state.errors)
				default:
					call, callResult = spread, index
				}
			}
		}
		// Only present, successful results can supply initialization facts.
		// Construction checks also need conversions that ran before failure.
		if status && (presence && actual == isZero || !presence && actual == notZero) {
			returned.successful = false
		}
		if status && !presence && actual != isZero {
			returned.mayFail = true
		}
		var failureSource valueSource
		if call != nil {
			// Forwarding an error as data, such as any, can hide the failure
			// payload from the outward summary. That summary needs both
			// sources when its results no longer distinguish success.
			failureSource = e.inferredSource(call, callResult, state, true)
		} else if binding, tracked := state.failures[variable]; tracked && state.errors[binding.status] == unknown {
			if e.forwardsError(statement, binding.status) {
				failureSource = binding.value
			} else {
				// The returned status cannot distinguish the two payload sources.
				returned.values[index] = combineSources([]valueSource{returned.values[index], binding.value})
			}
		}
		if failureSource.Kind != sourceUnknown {
			if forwarded == nil {
				forwarded = make([]valueSource, results.Len())
			}
			forwarded[index] = failureSource
		}
	}
	if returned.successful {
		e.recordDroppedGuards(statement, state)
	}
	e.returns = append(e.returns, returned)
	if forwarded != nil {
		e.returns = append(e.returns, sourceReturn{values: forwarded, mayFail: returned.mayFail})
	}
}

func (e *sourceEvaluator) forwardsError(statement *ast.ReturnStmt, status *types.Var) bool {
	index := errorResult(e.signature)
	if index < 0 {
		return false
	}
	if len(statement.Results) == 0 {
		return e.signature.Results().At(index) == status
	}
	identifier, ok := ast.Unparen(statement.Results[index]).(*ast.Ident)
	return ok && e.builder.pass.TypesInfo.ObjectOf(identifier) == status
}

func (e *sourceEvaluator) expression(expression ast.Expr, state sourceState) valueSource {
	if !e.complete || !e.work.take() {
		e.complete = false
		return valueSource{}
	}
	expression = ast.Unparen(expression)
	if value := e.builder.pass.TypesInfo.Types[expression]; value.IsNil() || zeroLiteral(value.Value) {
		source := valueSource{Kind: sourceZero}
		if value.Value != nil {
			source.ZeroKind = value.Value.Kind()
		}
		return source
	}
	switch expression := expression.(type) {
	case *ast.BinaryExpr:
		nilness := nilnessEvaluator{builder: e.builder, complete: true, work: &e.work}
		e.evaluateCondition(expression, state, &nilness)
		e.complete = e.complete && nilness.complete
	case *ast.Ident:
		if variable, ok := expressionObject(e.builder.pass.TypesInfo, expression).(*types.Var); ok {
			return state.boundValue(variable)
		}
	case *ast.SelectorExpr:
		if selection := e.builder.pass.TypesInfo.Selections[expression]; selection != nil && selection.Kind() == types.FieldVal {
			// Projection keeps the selected field's source. Checking
			// constructions in discarded fields requires separate evidence
			// for expressions evaluated before the selection.
			return projectSource(e.expression(expression.X, state), selection.Index())
		}
	case *ast.IndexExpr:
		return e.indexedArrayLiteral(expression, state)
	case *ast.StarExpr:
		return e.dereference(e.expression(expression.X, state))
	case *ast.UnaryExpr:
		if expression.Op == token.AND {
			return valueSource{Kind: sourcePointer, Values: []valueSource{e.expression(expression.X, state)}}
		}
		e.expression(expression.X, state)
	case *ast.CompositeLit:
		info := e.builder.pass.TypesInfo
		target := info.TypeOf(expression)
		if structure, ok := operandUnderlying(target).(*types.Struct); ok {
			parameter := declaredTypeParameter(target, e.signature)
			if parameter != 0 && len(expression.Elts) == 0 {
				return implicitZeroSource(target)
			}
			count := workBudget(structure.NumFields())
			if count > e.work {
				e.complete = false
				return valueSource{}
			}
			e.work -= count
			fields := make([]valueSource, structure.NumFields())
			for index := range fields {
				fields[index] = implicitZeroSource(structure.Field(index).Type())
			}
			for index, element := range expression.Elts {
				field, value := e.structLiteralField(structure, index, element)
				if field >= 0 {
					fields[field] = e.expression(value, state)
				}
				if !e.complete {
					return valueSource{}
				}
			}
			source := valueSource{Kind: sourceFields, Values: fields}
			if parameter != 0 && !zeroCompositeContents(info, expression) {
				source.ConstructionType = parameter
				e.recordConstruction(target, valueSource{Kind: sourceFields, ConstructionType: parameter})
			}
			return source
		}
		if _, array := target.Underlying().(*types.Array); array && len(expression.Elts) == 0 {
			return valueSource{Kind: sourceZero}
		}
		// Collection literals need no result summary to retain constructions
		// evaluated in their elements.
		_, mapping := target.Underlying().(*types.Map)
		for _, element := range expression.Elts {
			if keyed, ok := element.(*ast.KeyValueExpr); ok {
				if mapping {
					e.expression(keyed.Key, state)
				}
				element = keyed.Value
			}
			e.expression(element, state)
			if !e.complete {
				break
			}
		}
	case *ast.CallExpr:
		return e.call(expression, 0, state)
	}
	return valueSource{}
}

func (e *sourceEvaluator) structLiteralField(structure *types.Struct, index int, element ast.Expr) (int, ast.Expr) {
	if keyed, ok := element.(*ast.KeyValueExpr); ok {
		field := expressionObject(e.builder.pass.TypesInfo, keyed.Key)
		for position := range structure.NumFields() {
			if !e.work.take() {
				e.complete = false
				break
			}
			if structure.Field(position) == field {
				return position, keyed.Value
			}
		}
	} else if index < structure.NumFields() {
		return index, element
	}
	return -1, nil
}

func (e *sourceEvaluator) indexedArrayLiteral(expression *ast.IndexExpr, state sourceState) valueSource {
	literal, ok := ast.Unparen(expression.X).(*ast.CompositeLit)
	if !ok {
		return valueSource{}
	}
	info := e.builder.pass.TypesInfo
	array, ok := info.TypeOf(literal).Underlying().(*types.Array)
	index := info.Types[expression.Index].Value
	if !ok || index == nil {
		return valueSource{}
	}
	offset, known := constant.Int64Val(constant.ToInt(index))
	if !known || offset < 0 || offset >= array.Len() {
		return valueSource{}
	}
	var position int64
	for _, element := range literal.Elts {
		if !e.work.take() {
			e.complete = false
			return valueSource{}
		}
		if keyed, ok := element.(*ast.KeyValueExpr); ok {
			position, known = constant.Int64Val(constant.ToInt(info.Types[keyed.Key].Value))
			if !known {
				return valueSource{}
			}
			element = keyed.Value
		}
		if position == offset {
			return e.expression(element, state)
		}
		position++
	}
	return implicitZeroSource(array.Elem())
}

func (e *sourceEvaluator) call(call *ast.CallExpr, result int, state sourceState) valueSource {
	if !e.complete || !e.work.take() {
		e.complete = false
		return valueSource{}
	}
	if e.builder.pass.TypesInfo.Types[call.Fun].IsType() && len(call.Args) == 1 {
		target, operand := e.builder.pass.TypesInfo.TypeOf(call), e.builder.pass.TypesInfo.TypeOf(call.Args[0])
		if interfaceValueType(target) || types.Identical(target, operand) {
			return e.expression(call.Args[0], state)
		}
		// Keep the generic constructor check with an unknown operand for an
		// unsafe pointer conversion.
		var source valueSource
		if !unsafePointerConversion(operand, target) {
			source = e.expression(call.Args[0], state)
		}
		structure, structTarget := target.Underlying().(*types.Struct)
		conversion := valueSource{
			Kind:             sourceConversion,
			Values:           []valueSource{source},
			ConstructionType: declaredTypeParameter(target, e.signature),
			PreservesFields:  structTarget && types.IdenticalIgnoreTags(structure, operand.Underlying()),
		}
		e.recordConstruction(target, conversion)
		return conversion
	}
	// Argument constructions and effects run before the call, including for opaque callees.
	for _, argument := range call.Args {
		switch argument := ast.Unparen(argument).(type) {
		case *ast.CallExpr, *ast.CompositeLit, *ast.BinaryExpr, *ast.UnaryExpr:
			e.expression(argument, state)
		}
	}
	if builtin, ok := expressionObject(e.builder.pass.TypesInfo, call.Fun).(*types.Builtin); ok {
		switch builtin.Name() {
		case "new":
			pointee := implicitZeroSource(e.builder.pass.TypesInfo.TypeOf(call.Args[0]))
			if !e.builder.pass.TypesInfo.Types[call.Args[0]].IsType() {
				pointee = e.expression(call.Args[0], state)
			}
			return valueSource{Kind: sourcePointer, Values: []valueSource{pointee}}
		case "make":
			if _, slice := e.builder.pass.TypesInfo.TypeOf(call).Underlying().(*types.Slice); slice && len(call.Args) >= 2 {
				length := sourceLength{Constant: -1, Parameter: -1}
				if number := e.builder.pass.TypesInfo.Types[call.Args[1]].Value; number != nil && number.Kind() == constant.Int {
					length.Constant, _ = constant.Int64Val(number)
				} else {
					expression := call.Args[1]
					if size, ok := ast.Unparen(expression).(*ast.CallExpr); ok && len(size.Args) == 1 {
						if builtin, ok := expressionObject(e.builder.pass.TypesInfo, size.Fun).(*types.Builtin); ok && builtin.Name() == "len" {
							expression, length.FromLen = size.Args[0], true
						}
					}
					if source := e.expression(expression, state); source.Kind == sourceParameter && len(source.Path) == 0 {
						length.Parameter = source.Parameter
					}
				}
				return valueSource{Kind: sourceSlice, Length: length}
			}
		}
	}
	fact := e.calledSourceContract(call)
	defer e.invalidateCallProjections(call, fact, state)
	if fact != nil {
		for _, construction := range fact.Constructions {
			target := calledTypeArgument(e.builder.pass.TypesInfo, call, construction.ConstructionType)
			if declaredTypeParameter(target, e.signature) != 0 {
				e.recordConstruction(target, e.substituteCallSource(call, construction, state))
			}
		}
		return e.sourceFromResults(call, result, state, fact.Sources)
	}
	return valueSource{}
}

// A field read after a helper cannot rely on the caller's pre-call pointee.
func (e *sourceEvaluator) invalidateCallProjections(call *ast.CallExpr, fact *functionContract, state sourceState) {
	info := e.builder.pass.TypesInfo
	var signature *types.Signature
	if function, ok := expressionObject(info, call.Fun).(*types.Func); ok {
		signature = function.Type().(*types.Signature)
	} else if callee := info.TypeOf(call.Fun); callee != nil {
		signature, _ = callee.Underlying().(*types.Signature)
	}
	if signature == nil {
		return
	}
	for parameter := -1; parameter < signature.Params().Len(); parameter++ {
		if parameter == -1 && signature.Recv() == nil {
			continue
		}
		effect := fact.effectForParameter(parameter)
		if effect.Kind == mutationReadOnly {
			continue
		}
		if signature.Variadic() && parameter == signature.Params().Len()-1 {
			if call.Ellipsis.IsValid() {
				e.invalidateProjectedSpread(call.Args[len(call.Args)-1], state)
				continue
			}
			bound := info.TypeOf(call.Fun).Underlying().(*types.Signature)
			if first := bound.Params().Len() - 1; first < len(call.Args) {
				for _, argument := range call.Args[first:] {
					// The variadic slice may expose any of its packed pointers.
					e.invalidateProjectedArgument(argument, 0, state)
				}
			}
			continue
		}
		argument := callParameter(info, call, parameter)
		if len(argument.projection) == 0 {
			e.invalidateProjectedArgument(argument.expression, effect.ZeroField, state)
		}
	}
}

// An unresolved variadic slice can carry compatible local or borrowed
// pointers. Only weaken evidence already present on their projected fields.
func (e *sourceEvaluator) invalidateProjectedSpread(expression ast.Expr, state sourceState) {
	info := e.builder.pass.TypesInfo
	if info.Types[expression].IsNil() {
		return
	}
	if literal, ok := ast.Unparen(expression).(*ast.CompositeLit); ok && len(literal.Elts) == 0 {
		return
	}
	if variable := e.statusVariable(expression); variable != nil {
		source := state.values[variable]
		if source.Kind == sourceZero || source.Kind == sourceSlice && source.Length.Constant == 0 {
			return
		}
	}
	slice, ok := info.TypeOf(expression).Underlying().(*types.Slice)
	if !ok {
		return
	}
	pointer, ok := slice.Elem().Underlying().(*types.Pointer)
	if !ok {
		return
	}
	shape, ok := pointer.Elem().Underlying().(*types.Struct)
	if !ok {
		return
	}
	for variable, source := range state.values {
		if !e.work.take() {
			e.complete = false
			return
		}
		if source.Kind == sourcePointer && source.hasProjectedZero() &&
			types.Identical(pointer, variable.Type().Underlying()) {
			state.values[variable] = e.afterProjectedWrite(source, shape, 0)
		}
	}
}

func (source valueSource) hasProjectedZero() bool {
	return len(source.Values) == 1 && source.Values[0].hasZeroSource()
}

func (e *sourceEvaluator) invalidateProjectedArgument(argument ast.Expr, zeroField int, state sourceState) {
	variable := e.statusVariable(argument)
	if variable == nil {
		return
	}
	pointer, ok := variable.Type().Underlying().(*types.Pointer)
	if !ok {
		return
	}
	shape, ok := pointer.Elem().Underlying().(*types.Struct)
	if !ok {
		return
	}
	source := state.values[variable]
	updated := e.afterProjectedWrite(source, shape, zeroField)
	for alias, prior := range state.values {
		if !e.work.take() {
			e.complete = false
			return
		}
		if alias == variable || sameProjectedPointer(source, prior) {
			state.values[alias] = updated
			continue
		}
		if prior.Kind != sourcePointer || !prior.PointerMayAlias || source.Kind == sourcePointer && !source.PointerMayAlias {
			continue
		}
		if other, ok := alias.Type().Underlying().(*types.Pointer); ok && types.Identical(pointer.Elem(), other.Elem()) {
			state.values[alias] = e.afterProjectedWrite(prior, shape, 0)
		}
	}
}

func sameProjectedPointer(first, second valueSource) bool {
	if first.Kind == sourceParameter && second.Kind == sourceParameter {
		return first.Parameter == second.Parameter && slices.Equal(first.Path, second.Path)
	}
	return first.Kind == sourcePointer && second.Kind == sourcePointer &&
		len(first.Values) != 0 && len(second.Values) != 0 && &first.Values[0] == &second.Values[0]
}

// An unknown write invalidates borrowed projections. Keep any visible zero
// written before the call as one possible outcome of a later field read.
func (e *sourceEvaluator) afterProjectedWrite(source valueSource, shape *types.Struct, zeroField int) valueSource {
	if source.Kind != sourceParameter && source.Kind != sourcePointer {
		return valueSource{}
	}
	definite := zeroField > 0 && zeroField <= shape.NumFields()
	if !definite && source.Kind != sourcePointer {
		return valueSource{}
	}
	if !e.work.charge(shape.NumFields()) {
		e.complete = false
		return valueSource{}
	}
	fields := make([]valueSource, shape.NumFields())
	for index := range fields {
		field := projectSource(source, []int{index})
		switch {
		case definite && index == zeroField-1:
			// A write does not exempt an explicit conversion as a literal zero would.
			fields[index] = valueSource{Kind: sourceZero}
		case definite:
			fields[index] = field
		case field.hasZeroSource():
			fields[index] = combineSources([]valueSource{field, {}})
		}
	}
	return valueSource{
		Kind: sourcePointer, Values: []valueSource{{Kind: sourceFields, Values: fields}},
		PointerMayAlias: source.Kind == sourceParameter || source.PointerMayAlias,
	}
}

// Keep direct constructions even when projection discards the converted
// value or the helper supplies it to a send or a call with no result.
func (e *sourceEvaluator) recordConstruction(target types.Type, construction valueSource) {
	const maxConstructions = 16
	if construction.ConstructionType == 0 || len(e.constructions) >= maxConstructions || !types.Identical(target, exactOperandType(target)) {
		return
	}
	if construction.Kind == sourceConversion {
		argument := construction.Values[0]
		if argument.Kind != sourceParameter && argument.Kind != sourceZero {
			argument = valueSource{}
		}
		construction.Values = []valueSource{argument}
	}
	if !slices.ContainsFunc(e.constructions, func(prior valueSource) bool { return reflect.DeepEqual(prior, construction) }) {
		e.constructions = append(e.constructions, construction)
	}
}

func (e *sourceEvaluator) inferredSource(call *ast.CallExpr, result int, state sourceState, failed bool) valueSource {
	if fact := e.calledSourceContract(call); fact != nil {
		sources := fact.Sources
		if failed {
			sources = fact.FailedSources
		}
		return e.sourceFromResults(call, result, state, sources)
	}
	return valueSource{}
}

func (e *sourceEvaluator) sourceFromResults(call *ast.CallExpr, result int, state sourceState, sources []resultSource) valueSource {
	for _, source := range sources {
		if source.Result == result {
			return e.substituteCallSource(call, source.Value, state)
		}
	}
	return valueSource{}
}

func (e *sourceEvaluator) calledSourceContract(call *ast.CallExpr) *functionContract {
	if function, ok := expressionObject(e.builder.pass.TypesInfo, call.Fun).(*types.Func); ok && function.Origin() != e.object {
		return e.builder.function(function)
	}
	return nil
}

func (e *sourceEvaluator) substituteCallSource(call *ast.CallExpr, source valueSource, state sourceState) valueSource {
	arguments := make(map[int]valueSource)
	bound, complete := substituteSource(source, func(parameter int) valueSource {
		if value, evaluated := arguments[parameter]; evaluated {
			return value
		}
		var value valueSource
		if argument := callParameter(e.builder.pass.TypesInfo, call, parameter); argument.expression != nil {
			if argument.result < 0 {
				value = e.expression(argument.expression, state)
			} else if spread, ok := ast.Unparen(argument.expression).(*ast.CallExpr); ok {
				// Substitution sees each forwarded operand independently of its status.
				value = e.boundCallSource(spread, argument.result, state, true)
			}
			value = projectSource(value, argument.projection)
		}
		arguments[parameter] = value
		return value
	}, func(index int) int {
		return declaredTypeParameter(calledTypeArgument(e.builder.pass.TypesInfo, call, index), e.signature)
	}, 0, &e.work)
	e.complete = e.complete && complete
	return bound
}

func (e *sourceEvaluator) dereference(source valueSource) valueSource {
	if source.Kind == sourceChoice {
		alternatives := make([]valueSource, 0, len(source.Values))
		for _, child := range source.Values {
			if !e.work.take() {
				e.complete = false
				return valueSource{}
			}
			alternatives = append(alternatives, e.dereference(child))
		}
		return combineSources(alternatives)
	}
	if source.Kind == sourcePointer && len(source.Values) == 1 {
		return source.Values[0]
	}
	return valueSource{}
}

func projectSource(source valueSource, path []int) valueSource {
	const maxSourcePath = 8
	for index, field := range path {
		if source.Kind == sourcePointer && len(source.Values) == 1 {
			source = source.Values[0] // A field selection implicitly dereferences the pointer.
		}
		switch source.Kind {
		case sourceZero:
			return source
		case sourceParameter:
			if len(source.Path) == maxSourcePath {
				return valueSource{}
			}
			source.Path = append(slices.Clone(source.Path), field)
		case sourceFields:
			if field >= len(source.Values) {
				return valueSource{}
			}
			source = source.Values[field]
		case sourceConversion:
			if source.PreservesFields {
				return projectSource(source.Values[0], path[index:])
			}
			return valueSource{}
		case sourceChoice:
			projected := make([]valueSource, len(source.Values))
			for alternative, child := range source.Values {
				projected[alternative] = projectSource(child, path[index:])
			}
			return combineSources(projected)
		default:
			return valueSource{}
		}
	}
	return source
}

func implicitZeroSource(t types.Type) valueSource {
	source := valueSource{Kind: sourceZero}
	if basic, ok := t.Underlying().(*types.Basic); ok {
		switch info := basic.Info(); {
		case info&types.IsInteger != 0:
			source.ZeroKind = constant.Int
		case info&types.IsString != 0:
			source.ZeroKind = constant.String
		case info&types.IsBoolean != 0:
			source.ZeroKind = constant.Bool
		case info&types.IsFloat != 0:
			source.ZeroKind = constant.Float
		case info&types.IsComplex != 0:
			source.ZeroKind = constant.Complex
		}
	}
	return source
}

func substituteSource(source valueSource, parameter func(int) valueSource, typeParameter func(int) int, depth int, work *workBudget) (valueSource, bool) {
	if depth > maxSourceDepth || !work.take() {
		return valueSource{}, false
	}
	if source.Kind == sourceParameter {
		argument := projectSource(parameter(source.Parameter), source.Path)
		return argument, sourceFits(argument, depth, work)
	}
	source.Values = slices.Clone(source.Values)
	for index, child := range source.Values {
		bound, complete := substituteSource(child, parameter, typeParameter, depth+1, work)
		if !complete {
			return valueSource{}, false
		}
		source.Values[index] = bound
	}
	if source.ConstructionType != 0 {
		source.ConstructionType = typeParameter(source.ConstructionType)
	}
	if source.Kind == sourceSlice && source.Length.Parameter >= 0 {
		argument := parameter(source.Length.Parameter)
		if argument.Kind == sourceParameter && len(argument.Path) == 0 {
			source.Length.Parameter = argument.Parameter
		} else {
			source.Length.Parameter = -1
		}
	}
	if source.Kind == sourceChoice {
		return combineSources(source.Values), true
	}
	return source, true
}

func sourceFits(source valueSource, depth int, work *workBudget) bool {
	if depth > maxSourceDepth || !work.take() {
		return false
	}
	for _, child := range source.Values {
		if !sourceFits(child, depth+1, work) {
			return false
		}
	}
	return true
}

func combineSources(values []valueSource) valueSource {
	const maxAlternatives = 16
	var alternatives []valueSource
	var add func(valueSource) bool
	add = func(value valueSource) bool {
		if value.Kind == sourceChoice {
			for _, child := range value.Values {
				if !add(child) {
					return false
				}
			}
			return true
		}
		for _, existing := range alternatives {
			if reflect.DeepEqual(existing, value) {
				return true
			}
		}
		if len(alternatives) == maxAlternatives {
			return false
		}
		alternatives = append(alternatives, value)
		return true
	}
	for _, value := range values {
		if !add(value) {
			return valueSource{}
		}
	}
	if len(alternatives) == 1 {
		return alternatives[0]
	}
	return valueSource{Kind: sourceChoice, Values: alternatives}
}

func zeroLiteral(value constant.Value) bool {
	if value == nil {
		return false
	}
	switch value.Kind() {
	case constant.String:
		return constant.StringVal(value) == ""
	case constant.Bool:
		return !constant.BoolVal(value)
	case constant.Int, constant.Float:
		return constant.Sign(value) == 0
	case constant.Complex:
		return constant.Sign(constant.Real(value)) == 0 && constant.Sign(constant.Imag(value)) == 0
	}
	return false
}
