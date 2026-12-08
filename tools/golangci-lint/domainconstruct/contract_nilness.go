package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
)

type nilnessEnv map[*types.Var]truth

// A local AST proof of a boxed zero depends on one function type parameter.
// SSA flow only sees the result after the caller supplies a concrete type.
const boxedTypeZero truth = notZero + 1

type nilnessEvaluator struct {
	builder       *contractBuilder
	signature     *types.Signature
	result        int
	returns       []truth
	boxedZeroType int
	complete      bool
	work          *workBudget
}

func (e *nilnessEvaluator) function(body *ast.BlockStmt, initial nilnessEnv) truth {
	e.returns, e.complete = nil, true
	e.boxedZeroType = 0
	work := workBudget(maxInferenceWork)
	e.work = &work
	environment := maps.Clone(initial)
	if environment == nil {
		environment = make(nilnessEnv)
	}
	for result := range e.signature.Results().Variables() {
		environment[result] = isZero
	}
	remaining := e.block(body.List, []nilnessEnv{environment})
	if !e.complete || len(remaining) != 0 || len(e.returns) == 0 {
		return unknown
	}
	state := e.returns[0]
	for _, result := range e.returns[1:] {
		if result != state {
			return unknown
		}
	}
	return state
}

func (e *nilnessEvaluator) block(statements []ast.Stmt, states []nilnessEnv) []nilnessEnv {
	for _, statement := range statements {
		var next []nilnessEnv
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

func (e *nilnessEvaluator) statement(statement ast.Stmt, state nilnessEnv) []nilnessEnv {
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
	switch statement := statement.(type) {
	case *ast.BlockStmt:
		return e.block(statement.List, []nilnessEnv{state})
	case *ast.ReturnStmt:
		result := unknown
		if len(statement.Results) == 0 {
			result = state[e.signature.Results().At(e.result)]
		} else if len(statement.Results) == e.signature.Results().Len() {
			result = e.converted(statement.Results[e.result], e.signature.Results().At(e.result).Type(), state)
		} else if call, ok := ast.Unparen(statement.Results[0]).(*ast.CallExpr); ok {
			actual := e.builder.pass.TypesInfo.TypeOf(call).(*types.Tuple).At(e.result).Type()
			result = e.convertedResult(call, e.result, actual, e.signature.Results().At(e.result).Type(), state)
		}
		e.returns = append(e.returns, result)
		return nil
	case *ast.IfStmt:
		if statement.Init != nil {
			if next := e.statement(statement.Init, state); len(next) != 1 {
				e.complete = false
				return nil
			}
		}
		condition := e.condition(statement.Cond, state)
		var next []nilnessEnv
		if condition != isZero {
			branch := maps.Clone(state)
			e.refine(statement.Cond, notZero, branch)
			next = append(next, e.block(statement.Body.List, []nilnessEnv{branch})...)
		}
		if condition != notZero {
			branch := maps.Clone(state)
			e.refine(statement.Cond, isZero, branch)
			if statement.Else != nil {
				next = append(next, e.statement(statement.Else, branch)...)
			} else {
				next = append(next, branch)
			}
		}
		return next
	case *ast.AssignStmt:
		var values []truth
		for index, target := range statement.Lhs {
			value, _ := e.bindingTruth(statement.Rhs, index, len(statement.Lhs), e.builder.pass.TypesInfo.TypeOf(target), state)
			values = append(values, value)
		}
		for index, target := range statement.Lhs {
			if _, identifier := ast.Unparen(target).(*ast.Ident); !identifier {
				e.complete = false
				continue
			}
			if variable, ok := expressionObject(e.builder.pass.TypesInfo, target).(*types.Var); ok {
				if variable.Pkg() != nil && variable.Parent() == variable.Pkg().Scope() {
					e.complete = false
				}
				state[variable] = values[index]
			}
		}
	case *ast.DeclStmt:
		declaration, ok := statement.Decl.(*ast.GenDecl)
		if !ok || declaration.Tok != token.VAR {
			e.complete = false
			break
		}
		for _, spec := range declaration.Specs {
			spec := spec.(*ast.ValueSpec)
			for index, name := range spec.Names {
				variable := e.builder.pass.TypesInfo.Defs[name].(*types.Var)
				state[variable] = isZero
				if len(spec.Values) != 0 {
					value, supported := e.bindingTruth(spec.Values, index, len(spec.Names), variable.Type(), state)
					state[variable] = value
					e.complete = e.complete && supported
				}
			}
		}
	case *ast.ExprStmt:
		if call, ok := statement.X.(*ast.CallExpr); ok {
			if object, ok := expressionObject(e.builder.pass.TypesInfo, call.Fun).(*types.Builtin); ok && object.Name() == "panic" {
				return nil
			}
		}
	case *ast.EmptyStmt:
	default:
		e.complete = false
	}
	return []nilnessEnv{state}
}

func (e *nilnessEvaluator) bindingTruth(values []ast.Expr, index, bindings int, target types.Type, state nilnessEnv) (truth, bool) {
	if len(values) == bindings {
		return e.converted(values[index], target, state), true
	}
	if len(values) == 1 {
		if call, ok := ast.Unparen(values[0]).(*ast.CallExpr); ok {
			results := e.builder.pass.TypesInfo.TypeOf(call).(*types.Tuple)
			return e.convertedResult(call, index, results.At(index).Type(), target, state), true
		}
	}
	return unknown, false
}

func (e *nilnessEvaluator) converted(expression ast.Expr, target types.Type, state nilnessEnv) truth {
	actual := e.builder.pass.TypesInfo.TypeOf(expression)
	if _, tuple := actual.(*types.Tuple); tuple {
		return unknown
	}
	if target != nil {
		if basic, ok := target.Underlying().(*types.Basic); ok && basic.Info()&types.IsBoolean != 0 {
			return e.condition(expression, state)
		}
	}
	if boxedByConversion(actual, target) {
		return notZero
	}
	return e.conversionTruth(actual, target, e.expression(expression, state))
}

func boxedByConversion(actual, target types.Type) bool {
	if actual == nil || actual == types.Typ[types.UntypedNil] || !interfaceValueType(target) {
		return false
	}
	_, parameter := types.Unalias(actual).(*types.TypeParam)
	return !parameter && !interfaceValueType(actual)
}

func interfaceValueType(t types.Type) bool {
	if t == nil {
		return false
	}
	if _, parameter := types.Unalias(t).(*types.TypeParam); parameter {
		return false
	}
	_, ok := t.Underlying().(*types.Interface)
	return ok
}

func (e *nilnessEvaluator) convertedResult(call *ast.CallExpr, index int, actual, target types.Type, state nilnessEnv) truth {
	if boxedByConversion(actual, target) {
		return notZero
	}
	return e.conversionTruth(actual, target, e.call(call, index, state))
}

func (e *nilnessEvaluator) conversionTruth(actual, target types.Type, value truth) truth {
	if value == notZero && actual != nil && target != nil {
		from, fromInteger := collectionOperandShape(actual).(*types.Basic)
		to, toInteger := collectionOperandShape(target).(*types.Basic)
		if fromInteger && toInteger && from.Info()&types.IsInteger != 0 && to.Info()&types.IsInteger != 0 &&
			from.Info()&types.IsUntyped == 0 && to.Info()&types.IsUntyped == 0 {
			sizes := e.builder.pass.TypesSizes
			if sizes == nil || sizes.Sizeof(to) < sizes.Sizeof(from) {
				return unknown
			}
		}
	}
	_, generic := types.Unalias(actual).(*types.TypeParam)
	if !generic || !interfaceValueType(target) || value == notZero {
		return value
	}
	if value == isZero {
		if index := declaredTypeParameter(actual, e.signature); index != 0 && (e.boxedZeroType == 0 || e.boxedZeroType == index) {
			e.boxedZeroType = index
			return boxedTypeZero
		}
	}
	return unknown
}

func implicitlyAddressedVariable(info *types.Info, selector *ast.SelectorExpr) *types.Var {
	selection := info.Selections[selector]
	// A promoted pointer method also borrows the outer variable when all
	// embedded fields on the path to its receiver are values.
	if selection == nil || selection.Kind() != types.MethodVal || selection.Indirect() {
		return nil
	}
	receiver := selection.Obj().Type().(*types.Signature).Recv()
	if _, pointer := receiver.Type().Underlying().(*types.Pointer); pointer {
		variable, _ := expressionObject(info, selector.X).(*types.Var)
		return variable
	}
	return nil
}

func (e *nilnessEvaluator) expression(expression ast.Expr, state nilnessEnv) truth {
	if !e.work.take() {
		e.complete = false
		return unknown
	}
	expression = ast.Unparen(expression)
	if e.builder.pass.TypesInfo.Types[expression].IsNil() {
		return isZero
	}
	switch expression := expression.(type) {
	case *ast.Ident, *ast.SelectorExpr:
		if variable, ok := expressionObject(e.builder.pass.TypesInfo, expression).(*types.Var); ok {
			if value := state[variable]; value != unknown && !variable.IsField() {
				return value
			}
			if variable.Pkg() != nil && variable.Parent() == variable.Pkg().Scope() && e.builder.sentinel(variable) {
				return notZero
			}
		}
	case *ast.UnaryExpr:
		if expression.Op == token.AND {
			return notZero
		}
	case *ast.CallExpr:
		return e.call(expression, 0, state)
	}
	return unknown
}

func (e *nilnessEvaluator) call(call *ast.CallExpr, result int, state nilnessEnv) truth {
	if !e.work.take() {
		e.complete = false
		return unknown
	}
	if e.builder.pass.TypesInfo.Types[call.Fun].IsType() && len(call.Args) == 1 {
		info := e.builder.pass.TypesInfo
		target := info.TypeOf(call)
		operand := info.TypeOf(call.Args[0])
		if unsafePointerConversion(operand, target) {
			return unknown
		}
		targetShape := collectionOperandShape(target)
		if targetShape == nil {
			return unknown
		}
		switch shape := targetShape.(type) {
		case *types.Slice:
			operandShape := collectionOperandShape(operand)
			if operandShape == nil {
				// A mixed string and slice constraint can change nilness.
				return unknown
			}
			if basic, ok := operandShape.(*types.Basic); ok && basic.Info()&types.IsString != 0 {
				// Converting even an empty string produces a non-nil byte or rune slice.
				return notZero
			}
		case *types.Array:
			if _, slice := collectionOperandShape(operand).(*types.Slice); slice {
				if shape.Len() == 0 {
					return isZero
				}
				return unknown // Slice nilness says nothing about the copied elements.
			}
		case *types.Basic:
			if shape.Kind() == types.String {
				if _, slice := operand.Underlying().(*types.Slice); slice {
					return unknown // A non-nil slice may still have length zero.
				}
			}
		}
		return e.converted(call.Args[0], target, state)
	}
	object := expressionObject(e.builder.pass.TypesInfo, call.Fun)
	if builtin, ok := object.(*types.Builtin); ok && builtin.Name() == "new" {
		return notZero
	}
	function, ok := object.(*types.Func)
	if !ok {
		return unknown
	}
	if function.Pkg() != nil {
		path, name := function.Pkg().Path(), function.Name()
		if path == "errors" && name == "New" || path == "fmt" && name == "Errorf" {
			return notZero
		}
		if path == "errors" && name == "Join" && !call.Ellipsis.IsValid() {
			joined := isZero
			for _, argument := range call.Args {
				if _, tuple := e.builder.pass.TypesInfo.TypeOf(argument).(*types.Tuple); tuple {
					return unknown
				}
				switch e.converted(argument, types.Universe.Lookup("error").Type(), state) {
				case notZero:
					return notZero
				case unknown:
					joined = unknown
				case boxedTypeZero:
					if joined == isZero {
						joined = boxedTypeZero
					}
				}
			}
			return joined
		}
	}
	if fact := e.builder.function(function); fact != nil {
		for _, rule := range fact.Errors {
			if rule.Result != result {
				continue
			}
			value := unknown
			if rule.Parameter >= 0 {
				argument := callParameter(e.builder.pass.TypesInfo, call, rule.Parameter)
				if argument.expression == nil {
					continue
				}
				if argument.result < 0 {
					value = e.converted(argument.expression, argument.formal, state)
				} else if spread, ok := ast.Unparen(argument.expression).(*ast.CallExpr); ok {
					value = e.convertedResult(spread, argument.result, argument.actual, argument.formal, state)
				}
			}
			typeArgument := calledTypeArgument(e.builder.pass.TypesInfo, call, rule.BoxedZeroType)
			if state := rule.resultTruth(value, typeArgument); state != unknown {
				return state
			}
		}
	}
	return unknown
}

func (e *nilnessEvaluator) condition(expression ast.Expr, state nilnessEnv) truth {
	if literal := e.builder.pass.TypesInfo.Types[expression].Value; literal != nil && literal.Kind() == constant.Bool {
		if constant.BoolVal(literal) {
			return notZero
		}
		return isZero
	}
	switch expression := ast.Unparen(expression).(type) {
	case *ast.UnaryExpr:
		if expression.Op == token.NOT {
			if result := e.condition(expression.X, state); result == isZero || result == notZero {
				return opposite(result)
			}
		}
	case *ast.BinaryExpr:
		if operand, equal := e.comparedStatus(expression); operand != nil {
			result := e.expression(operand, state)
			if result == isZero || result == notZero {
				if result == equal {
					return notZero
				}
				return isZero
			}
		}
		if expression.Op == token.LAND || expression.Op == token.LOR {
			shortCircuit := isZero
			if expression.Op == token.LOR {
				shortCircuit = notZero
			}
			left := e.condition(expression.X, state)
			if left == shortCircuit {
				return left
			}
			right := e.condition(expression.Y, state)
			if right == shortCircuit || left == opposite(shortCircuit) {
				return right
			}
		}
	}
	return e.expression(expression, state)
}

func (e *nilnessEvaluator) refine(expression ast.Expr, value truth, state nilnessEnv) {
	switch expression := ast.Unparen(expression).(type) {
	case *ast.Ident:
		if variable, ok := e.builder.pass.TypesInfo.ObjectOf(expression).(*types.Var); ok && !packageVariable(variable) {
			if basic, ok := variable.Type().Underlying().(*types.Basic); ok && basic.Info()&types.IsBoolean != 0 {
				state[variable] = value
			}
		}
	case *ast.UnaryExpr:
		if expression.Op == token.NOT {
			e.refine(expression.X, opposite(value), state)
		}
	case *ast.BinaryExpr:
		if operand, equal := e.comparedStatus(expression); operand != nil {
			if value == isZero {
				equal = opposite(equal)
			}
			if id, ok := ast.Unparen(operand).(*ast.Ident); ok {
				if variable, ok := e.builder.pass.TypesInfo.ObjectOf(id).(*types.Var); ok && !packageVariable(variable) {
					state[variable] = equal
				}
			}
		} else if expression.Op == token.LAND && value == notZero || expression.Op == token.LOR && value == isZero {
			e.refine(expression.X, value, state)
			e.refine(expression.Y, value, state)
		}
	}
}

// For true comparisons, return the status operand and the truth it must have.
func (e *nilnessEvaluator) comparedStatus(binary *ast.BinaryExpr) (ast.Expr, truth) {
	if binary.Op != token.EQL && binary.Op != token.NEQ {
		return nil, unknown
	}
	info := e.builder.pass.TypesInfo
	for _, pair := range [][2]ast.Expr{{binary.X, binary.Y}, {binary.Y, binary.X}} {
		literal := info.Types[pair[1]]
		state := isZero
		if !literal.IsNil() {
			if literal.Value == nil || literal.Value.Kind() != constant.Bool {
				continue
			}
			if basic, ok := info.TypeOf(pair[0]).Underlying().(*types.Basic); !ok || basic.Info()&types.IsBoolean == 0 {
				continue
			}
			if constant.BoolVal(literal.Value) {
				state = notZero
			}
		}
		if binary.Op == token.NEQ {
			state = opposite(state)
		}
		return pair[0], state
	}
	return nil, unknown
}
