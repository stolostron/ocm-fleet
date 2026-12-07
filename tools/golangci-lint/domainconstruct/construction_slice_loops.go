package domainconstruct

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

// Drop entry bounds that a loop iteration may rebind. A later assignment
// in the body can establish a new bound for the copy that follows it.
func (c *checker) widenLoopLengths(body *ast.BlockStmt, post ast.Stmt, incoming map[*types.Var]storageBinding) {
	if len(incoming) == 0 {
		return
	}
	forgetLength := func(binding storageBinding, assignsEmpty bool) storageBinding {
		if binding.length.tracked {
			if binding.length.length == 0 && assignsEmpty {
				binding.length.capacity = unknownSliceBound
			} else {
				binding.length = fixedSliceLength(unknownSliceBound)
			}
		}
		return binding
	}
	widen := func(target descriptorTarget, assignsEmpty bool) {
		if _, storedBeforeLoop := incoming[target.variable]; !storedBeforeLoop {
			return
		}
		binding := c.descriptorStorage(target)
		if widened := forgetLength(binding, assignsEmpty); widened != binding {
			root := c.storageAliases[target.variable]
			c.setStorageBinding(target.variable, replaceDescriptor(root, target.variable.Type(), target.path, widened))
		}
	}
	visit := func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.AssignStmt:
			for index, target := range node.Lhs {
				typ := c.pass.TypesInfo.TypeOf(target)
				if typ == nil {
					continue
				}
				if _, slice := operandUnderlying(typ).(*types.Slice); !slice {
					continue
				}
				empty := len(node.Lhs) == len(node.Rhs) && c.emptyTransferOperand(node.Rhs[index])
				switch target := ast.Unparen(target).(type) {
				case *ast.Ident:
					if variable, _ := c.pass.TypesInfo.ObjectOf(target).(*types.Var); variable != nil {
						widen(descriptorTarget{variable: variable}, empty)
					}
				case *ast.StarExpr:
					if pointers := c.descriptorBinding(target.X).descriptors; pointers != nil {
						for _, pointed := range pointers.targets {
							widen(pointed, empty)
						}
					}
				default:
					if member, ok := c.copiedLocation(target); ok {
						widen(member, empty)
					} else if address, root, _ := c.sliceSlotAtExpression(target, nil); root != nil && address.index != unknownSliceBound {
						binding := c.slotAddressBinding(address, storageBinding{}, nil)
						if widened := forgetLength(binding, empty); widened != binding {
							c.applySliceWrite(sliceWrite{
								kind: sliceAssign, destination: address.slice, index: address.index,
								path: address.path, row: address.row, element: widened, selection: address.selection,
							}, nil, nil)
						}
					}
				}
			}
		}
		return true
	}
	ast.Inspect(body, visit)
	if post != nil {
		ast.Inspect(post, visit)
	}
}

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
	if view.dynamicLow || view.end == unknownSliceBound && !view.coversTrackedTail() {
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
			if info.Types[node.Fun].IsType() {
				continue
			}
			if source := c.sliceCloneOperand(node); source != nil {
				if !c.independentSliceCopy(source, written) {
					return false
				}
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
				if node.Ellipsis.IsValid() && !c.independentSliceCopy(node.Args[1], written) {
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

// A whole-slice copy can observe other iterations' rows. Scalar element
// copies, such as cloning the current row's bytes, cannot read these slots.
func (c *checker) independentSliceCopy(source ast.Expr, written storageSliceSpan) bool {
	shape, slice := operandUnderlying(c.pass.TypesInfo.TypeOf(source)).(*types.Slice)
	if !slice || !ownershipBearingValue(shape.Elem()) {
		return true
	}
	backing, _ := c.repackedSource(source, nil)
	return backing != nil && !backing.missing && !slices.ContainsFunc(backing.views, func(view storageSliceView) bool {
		return view.origin == written.origin
	})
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

type sliceFillReplay struct {
	index *types.Var
	reads map[*types.Var]*sliceSlotAddress
}

// A simple slice read or temporary preserves its per-row source at the time of
// evaluation. A replacement of the temporary ends that relationship.
func (c *checker) fillRead(value ast.Expr, replay *sliceFillReplay, ancestors []ast.Node) *sliceSlotAddress {
	base, path := c.copiedMemberPath(value)
	if slot := c.sliceIndex(base); slot != nil && c.usesSliceIndex(slot.Index, replay.index) {
		return c.fillSource(slot.X, c.pass.TypesInfo.TypeOf(slot), path, ancestors)
	}
	if identifier, ok := ast.Unparen(base).(*ast.Ident); ok {
		variable, _ := c.pass.TypesInfo.ObjectOf(identifier).(*types.Var)
		if prior := replay.reads[variable]; prior != nil {
			address := *prior
			address.path = append(path, prior.path...)
			return &address
		}
	}
	return nil
}

func (c *checker) fillSource(slice ast.Expr, row types.Type, path []int64, ancestors []ast.Node) *sliceSlotAddress {
	backing, owner := c.repackedSource(slice, ancestors)
	if backing == nil || owner.policy != nil || backing.missing || len(backing.views) != 1 || backing.views[0].dynamicLow {
		return nil
	}
	return &sliceSlotAddress{slice: backing, row: row, index: unknownSliceBound, path: path}
}

func (c *checker) applyCompleteSliceFill(body *ast.BlockStmt, index, value *types.Var, source ast.Expr, ancestors []ast.Node) {
	replay := &sliceFillReplay{index: index, reads: make(map[*types.Var]*sliceSlotAddress)}
	if value != nil {
		replay.reads[value] = c.fillSource(source, value.Type(), nil, ancestors)
	}
	ancestors = append(ancestors, body)
	for _, statement := range body.List {
		assignment := statement.(*ast.AssignStmt)
		var reads map[*types.Var]*sliceSlotAddress
		for index, target := range assignment.Lhs {
			base, path := c.copiedMemberPath(target)
			if identifier, ok := ast.Unparen(base).(*ast.Ident); ok && identifier.Name != "_" {
				if len(path) != 0 && !ownershipBearingValue(c.pass.TypesInfo.TypeOf(target)) {
					continue // A scalar edit preserves the row's reference members.
				}
				variable, _ := c.pass.TypesInfo.ObjectOf(identifier).(*types.Var)
				if reads == nil {
					reads = make(map[*types.Var]*sliceSlotAddress)
				}
				reads[variable] = nil
				if len(path) == 0 {
					reads[variable] = c.fillRead(assignment.Rhs[index], replay, ancestors)
				}
			}
		}
		c.bindLocalStorage(len(assignment.Lhs), func(index int) ast.Expr { return assignment.Lhs[index] }, assignment.Rhs, ancestors, replay)
		for variable, read := range reads {
			replay.reads[variable] = read
		}
	}
	c.leaveStorageScope(body)
}
