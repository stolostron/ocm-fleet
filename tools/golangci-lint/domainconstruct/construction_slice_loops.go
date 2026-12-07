package domainconstruct

import (
	"go/ast"
	"go/token"
	"go/types"
)

// A straight-line iteration can update every slot of an unchanged slice
// view. Check the body first with ordinary indexed accesses, then apply the
// complete writes at the exit. A zero-iteration path has no slots to update.
func (c *checker) completeSliceFill(body *ast.BlockStmt, source ast.Expr, index, value *types.Var, ancestors []ast.Node) bool {
	if index == nil {
		return false
	}
	slice, owner := c.repackedSource(source, ancestors)
	if slice == nil || owner.policy != nil || slice.missing || len(slice.views) != 1 {
		return false
	}
	view := slice.views[0]
	if view.dynamicLow || view.end == unknownSliceBound && !view.endsAtBackingLimit {
		return false
	}
	scope := c.pass.TypesInfo.Scopes[body]
	wroteSlot := false
	for _, statement := range body.List {
		assignment, ok := statement.(*ast.AssignStmt)
		if !ok || assignment.Tok != token.ASSIGN && assignment.Tok != token.DEFINE || len(assignment.Lhs) != len(assignment.Rhs) {
			return false
		}
		for _, target := range assignment.Lhs {
			base, _ := c.copiedMemberPath(target)
			if identifier, ok := ast.Unparen(base).(*ast.Ident); ok {
				variable, _ := c.pass.TypesInfo.ObjectOf(identifier).(*types.Var)
				if identifier.Name == "_" || variable != nil && variable != index && (variable == value || variable.Parent() == scope) {
					continue
				}
			}
			slot, _ := c.sliceMemberPath(target)
			if slot == nil || !c.usesSliceIndex(slot.Index, index) {
				return false
			}
			if _, named := c.withoutStorageWrappers(slot.X).(*ast.Ident); !named {
				return false // The destination descriptor must be stable across iterations.
			}
			destination, owner := c.repackedSource(slot.X, ancestors)
			if destination == nil || owner.policy != nil || destination.missing || len(destination.views) != 1 ||
				destination.views[0].storageSliceSpan != view.storageSliceSpan {
				return false
			}
			wroteSlot = true
		}
		for _, source := range assignment.Rhs {
			if !c.independentSliceIteration(source, index, scope, view.storageSliceSpan) {
				return false
			}
		}
	}
	return wroteSlot
}

func (c *checker) independentSliceIteration(expression ast.Expr, index *types.Var, scope *types.Scope, written storageSliceSpan) bool {
	info := c.pass.TypesInfo
	for node := range ast.Preorder(expression) {
		switch node := node.(type) {
		case *ast.CallExpr:
			if info.Types[node.Fun].IsType() || c.sliceCloneOperand(node) != nil {
				continue
			}
			builtin, ok := expressionObject(info, node.Fun).(*types.Builtin)
			if !ok {
				return false
			}
			switch builtin.Name() {
			case "len", "cap", "make":
			case "append":
				if len(node.Args) < 2 || !c.detachedAppendDestination(node.Args[0]) {
					return false
				}
			default:
				return false
			}
		case *ast.IndexExpr:
			if _, slice := operandUnderlying(info.TypeOf(node.X)).(*types.Slice); slice && !c.sameIterationRead(node, index, scope, written) {
				return false
			}
		case *ast.SelectorExpr:
			if selection := info.Selections[node]; selection != nil && selection.Indirect() {
				return false
			}
		case *ast.UnaryExpr:
			if node.Op == token.ARROW || node.Op == token.AND {
				return false
			}
		case *ast.FuncLit, *ast.StarExpr:
			return false
		}
	}
	return true
}

func (c *checker) sameIterationRead(read *ast.IndexExpr, index *types.Var, scope *types.Scope, written storageSliceSpan) bool {
	base, named := ast.Unparen(read.X).(*ast.Ident)
	if !named || !c.usesSliceIndex(read.Index, index) {
		return false
	}
	variable, _ := c.pass.TypesInfo.ObjectOf(base).(*types.Var)
	if variable == nil || variable.Parent() == scope {
		return false // A descriptor formed inside the loop can select another slot.
	}
	if slice := c.storageAliases[variable].repacked; slice != nil {
		for _, view := range slice.views {
			if view.origin == written.origin && (view.dynamicLow || view.low != written.low) {
				return false // A shifted view selects another iteration's slot.
			}
		}
	}
	return true
}

func (c *checker) detachedAppendDestination(expression ast.Expr) bool {
	info := c.pass.TypesInfo
	switch value := ast.Unparen(expression).(type) {
	case *ast.CallExpr:
		return info.Types[value.Fun].IsType() && len(value.Args) == 1 && info.Types[value.Args[0]].IsNil()
	case *ast.CompositeLit:
		return len(value.Elts) == 0
	default:
		return c.zeroCapacitySlice(expression)
	}
}

func (c *checker) sliceLengthOperand(expression ast.Expr) ast.Expr {
	if call, ok := ast.Unparen(expression).(*ast.CallExpr); ok && len(call.Args) == 1 {
		if builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin); ok && builtin.Name() == "len" {
			return call.Args[0]
		}
	}
	return nil
}

func (c *checker) countedSliceIteration(statement *ast.ForStmt) (ast.Expr, *types.Var) {
	init, defines := statement.Init.(*ast.AssignStmt)
	if !defines || init.Tok != token.DEFINE || len(init.Lhs) != 1 || len(init.Rhs) != 1 ||
		!constantZero(c.pass.TypesInfo.Types[init.Rhs[0]].Value) {
		return nil, nil
	}
	identifier, _ := init.Lhs[0].(*ast.Ident)
	index, _ := c.pass.TypesInfo.Defs[identifier].(*types.Var)
	condition, compares := ast.Unparen(statement.Cond).(*ast.BinaryExpr)
	post, increments := statement.Post.(*ast.IncDecStmt)
	if index == nil || !compares || condition.Op != token.LSS || !c.usesSliceIndex(condition.X, index) ||
		!increments || post.Tok != token.INC || !c.usesSliceIndex(post.X, index) {
		return nil, nil
	}
	return c.sliceLengthOperand(condition.Y), index
}

func (c *checker) usesSliceIndex(expression ast.Expr, index *types.Var) bool {
	identifier, ok := ast.Unparen(expression).(*ast.Ident)
	return ok && c.pass.TypesInfo.ObjectOf(identifier) == index
}

func (c *checker) applyCompleteSliceFill(body *ast.BlockStmt, ancestors []ast.Node) {
	ancestors = append(ancestors, body)
	for _, statement := range body.List {
		assignment := statement.(*ast.AssignStmt)
		c.bindLocalStorage(len(assignment.Lhs), func(index int) ast.Expr { return assignment.Lhs[index] }, assignment.Rhs, ancestors, true)
	}
	c.leaveStorageScope(body)
}
