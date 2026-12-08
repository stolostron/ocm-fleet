package domainconstruct

import (
	"go/ast"
	"go/token"
	"go/types"
)

type mutationKind uint8

const (
	mutationUnknown mutationKind = iota
	mutationReadOnly
	mutationZero
	mutationNonzero
)

// Only small, unconditional scalar writes and demonstrably read-only uses are
// summarized. Conditional writes, aliases, escaping addresses, and unsupported
// bodies remain possible mutations; a function's name grants no contract.
type parameterEffect struct {
	Parameter        int
	Kind             mutationKind
	LocalStorageOnly bool
	LastWrite        int
	Publishes        bool
	ZeroField        int // One-based index of the sole field reset by the helper.
}

func (fact *functionContract) effectForParameter(index int) parameterEffect {
	if fact != nil {
		for _, effect := range fact.Effects {
			if effect.Parameter == index {
				return effect
			}
		}
	}
	return parameterEffect{}
}

func (b *contractBuilder) inferEffects(object *types.Func, declaration *ast.FuncDecl) []parameterEffect {
	signature := object.Type().(*types.Signature)
	var effects []parameterEffect
	for index := -1; index < signature.Params().Len(); index++ {
		var parameter *types.Var
		if index == -1 {
			parameter = signature.Recv()
		} else {
			parameter = signature.Params().At(index)
		}
		if parameter == nil {
			continue
		}
		if _, scalar := parameter.Type().Underlying().(*types.Basic); scalar {
			continue // Scalar arguments cannot expose mutable caller storage.
		}
		effect := b.parameterEffect(parameter, declaration.Body)
		if effect.Kind != mutationUnknown || effect.Publishes || effect.ZeroField != 0 {
			effect.Parameter = index
			effects = append(effects, effect)
		}
	}
	return effects
}

func (b *contractBuilder) parameterEffect(parameter *types.Var, body *ast.BlockStmt) parameterEffect {
	effect := parameterEffect{Kind: mutationReadOnly}
	if len(body.List) == 1 {
		effect.ZeroField = b.directFieldReset(parameter, body.List[0])
	}
	// Record only direct writes in the function's top-level statement list.
	// Early exits and control flow prevent claiming a definite postcondition.
	writes := make(map[*ast.StarExpr]mutationKind)
	straight := true
	var lastWrite token.Pos
	for _, statement := range body.List {
		switch statement := statement.(type) {
		case *ast.AssignStmt:
			if straight && statement.Tok == token.ASSIGN && len(statement.Lhs) == 1 && len(statement.Rhs) == 1 {
				if target, ok := ast.Unparen(statement.Lhs[0]).(*ast.StarExpr); ok && expressionObject(b.pass.TypesInfo, target.X) == parameter {
					if value := b.pass.TypesInfo.Types[statement.Rhs[0]].Value; value != nil {
						write := mutationNonzero
						if constantZero(value) {
							write = mutationZero
						}
						writes[target] = write
						lastWrite = statement.End()
					}
				}
			}
		case *ast.DeclStmt, *ast.EmptyStmt:
		default:
			straight = false
		}
	}
	var ancestors []ast.Node
	ast.Inspect(body, func(node ast.Node) bool {
		if node == nil {
			ancestors = ancestors[:len(ancestors)-1]
			return true
		}
		// A later call or handoff can expose the write to another mutator.
		afterLastWrite := !lastWrite.IsValid() || node.Pos() >= lastWrite
		if lastWrite.IsValid() && afterLastWrite && b.mayChangeAfterWrite(node) {
			effect.Kind = mutationUnknown
		}
		switch node := node.(type) {
		case *ast.AssignStmt:
			for index, target := range node.Lhs {
				if b.packageStorage(target) {
					if afterLastWrite {
						effect.LocalStorageOnly = true // A borrowed argument may address the same global.
					}
					if len(node.Rhs) == len(node.Lhs) && b.pass.TypesInfo.TypeOf(node.Rhs[index]) != nil &&
						expressionObject(b.pass.TypesInfo, node.Rhs[index]) == parameter &&
						referenceBearingValue(b.pass.TypesInfo.TypeOf(node.Rhs[index])) {
						effect.Publishes = true
					}
				}
			}
		case *ast.IncDecStmt:
			if afterLastWrite && b.packageStorage(node.X) {
				effect.LocalStorageOnly = true
			}
		case *ast.RangeStmt:
			if afterLastWrite && node.Tok == token.ASSIGN && (b.packageStorage(node.Key) || b.packageStorage(node.Value)) {
				effect.LocalStorageOnly = true
			}
		case *ast.CallExpr:
			if afterLastWrite && len(node.Args) != 0 {
				if builtin, ok := expressionObject(b.pass.TypesInfo, node.Fun).(*types.Builtin); ok {
					switch builtin.Name() {
					case "clear", "copy", "append":
						effect.LocalStorageOnly = effect.LocalStorageOnly || b.packageStorage(node.Args[0])
					}
				}
			}
		}
		if id, ok := node.(*ast.Ident); ok && b.pass.TypesInfo.ObjectOf(id) == parameter {
			parent := ancestors[len(ancestors)-1]
			readOnly := false
			switch parent := parent.(type) {
			case *ast.StarExpr:
				if _, scalar := b.pass.TypesInfo.TypeOf(parent).Underlying().(*types.Basic); scalar {
					readOnly = true
					outer := len(ancestors) - 2
					for outer >= 0 {
						if _, parenthesized := ancestors[outer].(*ast.ParenExpr); !parenthesized {
							break
						}
						outer--
					}
					if outer >= 0 {
						switch enclosing := ancestors[outer].(type) {
						case *ast.AssignStmt:
							for _, target := range enclosing.Lhs {
								if ast.Unparen(target) == parent {
									readOnly = false
									if write, ok := writes[parent]; ok && effect.Kind != mutationUnknown {
										effect.Kind, readOnly = write, true
									}
								}
							}
						case *ast.IncDecStmt:
							readOnly = false
						case *ast.RangeStmt:
							readOnly = ast.Unparen(enclosing.Key) != parent && ast.Unparen(enclosing.Value) != parent
						case *ast.UnaryExpr:
							readOnly = enclosing.Op != token.AND
						case *ast.SelectorExpr:
							if selection := b.pass.TypesInfo.Selections[enclosing]; selection != nil && selection.Kind() == types.MethodVal {
								receiver := selection.Obj().Type().(*types.Signature).Recv()
								_, pointer := receiver.Type().Underlying().(*types.Pointer)
								readOnly = !pointer
							}
						}
					}
				}
			case *ast.SelectorExpr:
				if selection := b.pass.TypesInfo.Selections[parent]; selection != nil && selection.Kind() == types.FieldVal &&
					len(selection.Index()) == 1 {
					_, scalar := selection.Type().Underlying().(*types.Basic)
					_, returned := ancestors[len(ancestors)-2].(*ast.ReturnStmt)
					readOnly = scalar && returned
				}
			case *ast.BinaryExpr:
				readOnly = parent.Op == token.EQL || parent.Op == token.NEQ
			case *ast.CallExpr:
				if builtin, ok := expressionObject(b.pass.TypesInfo, parent.Fun).(*types.Builtin); ok {
					readOnly = builtin.Name() == "len" || builtin.Name() == "cap"
				}
			}
			if !readOnly {
				effect.Kind = mutationUnknown
			}
		}
		ancestors = append(ancestors, node)
		return true
	})
	if effect.Kind == mutationZero || effect.Kind == mutationNonzero {
		effect.LastWrite = int(lastWrite - body.Pos())
	}
	return effect
}

func (b *contractBuilder) directFieldReset(parameter *types.Var, statement ast.Stmt) int {
	assignment, ok := statement.(*ast.AssignStmt)
	if !ok || assignment.Tok != token.ASSIGN || len(assignment.Lhs) != 1 || len(assignment.Rhs) != 1 {
		return 0
	}
	field, ok := ast.Unparen(assignment.Lhs[0]).(*ast.SelectorExpr)
	if !ok || expressionObject(b.pass.TypesInfo, field.X) != parameter {
		return 0
	}
	selection := b.pass.TypesInfo.Selections[field]
	if selection == nil || selection.Kind() != types.FieldVal || !selection.Indirect() || len(selection.Index()) != 1 {
		return 0
	}
	if _, scalar := selection.Type().Underlying().(*types.Basic); !scalar {
		return 0
	}
	if typ := b.pass.TypesInfo.Types[assignment.Rhs[0]]; zeroLiteral(typ.Value) {
		return selection.Index()[0] + 1
	}
	return 0
}

func (b *contractBuilder) packageStorage(target ast.Expr) bool {
	return packageVariable(storageRootVariable(b.pass.TypesInfo, target))
}

func packageVariable(variable *types.Var) bool {
	return variable != nil && variable.Pkg() != nil && variable.Parent() == variable.Pkg().Scope()
}

func storageRootVariable(info *types.Info, target ast.Expr) *types.Var {
	for {
		var object types.Object
		switch targetExpr := ast.Unparen(target).(type) {
		case *ast.Ident:
			object = info.ObjectOf(targetExpr)
		case *ast.SelectorExpr:
			if info.Selections[targetExpr] != nil {
				target = targetExpr.X
				continue
			}
			object = info.ObjectOf(targetExpr.Sel)
		case *ast.StarExpr:
			target = targetExpr.X
			continue
		case *ast.IndexExpr:
			target = targetExpr.X
			continue
		case *ast.SliceExpr:
			target = targetExpr.X
			continue
		default:
			return nil
		}
		variable, _ := object.(*types.Var)
		return variable
	}
}

func (b *contractBuilder) mayChangeAfterWrite(node ast.Node) bool {
	switch node := node.(type) {
	case *ast.CallExpr:
		return !b.pass.TypesInfo.Types[node.Fun].IsType()
	case *ast.SendStmt:
		return true
	case *ast.RangeStmt:
		// A function range calls its iterator and a channel range receives.
		switch operandUnderlying(b.pass.TypesInfo.TypeOf(node.X)).(type) {
		case *types.Signature, *types.Chan:
			return true
		}
	case *ast.UnaryExpr:
		return node.Op == token.ARROW
	}
	return false
}

func referenceBearingValue(t types.Type) bool {
	return containsReference(t, false)
}

func ownershipBearingValue(t types.Type) bool {
	return containsReference(t, true)
}

func containsReference(t types.Type, ownership bool) bool {
	if t == nil || ownership && timestampValue(t) {
		return false
	}
	if referenceValueType(t) {
		return true
	}
	switch shape := t.Underlying().(type) {
	case *types.Array:
		return shape.Len() != 0 && containsReference(shape.Elem(), ownership)
	case *types.Struct:
		for field := range shape.Fields() {
			if containsReference(field.Type(), ownership) {
				return true
			}
		}
	}
	return false
}
