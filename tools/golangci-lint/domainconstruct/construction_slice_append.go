package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/types"
)

func (c *checker) appendCall(call *ast.CallExpr) bool {
	builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin)
	return ok && builtin.Name() == "append" && len(call.Args) >= 2
}

func (c *checker) repackedAppend(call *ast.CallExpr, ancestors []ast.Node) *repackedSlice {
	if result := c.appendResults[call]; result != nil {
		return result
	}
	result, _ := c.appendStorage(call, ancestors)
	return result
}

func (c *checker) applyAppend(call *ast.CallExpr, ancestors []ast.Node) {
	// Scalar elements cannot establish reference bindings in a slot.
	slice, ok := operandUnderlying(c.pass.TypesInfo.TypeOf(call)).(*types.Slice)
	if !ok || !ownershipBearingValue(slice.Elem()) {
		return
	}
	result, write := c.appendStorage(call, ancestors)
	if len(write.destination.views) != 0 {
		c.applySliceWrite(write, ancestors, nil)
	}
	if c.appendResults == nil {
		c.appendResults = make(map[*ast.CallExpr]*repackedSlice)
	}
	c.appendResults[call] = result
}

// Copy the added values into the result's tail. When reuse is possible, the
// same write also updates established aliases of the destination backing.
func (c *checker) appendStorage(call *ast.CallExpr, ancestors []ast.Node) (*repackedSlice, sliceWrite) {
	prefix := c.appendPrefix(call.Args[0], ancestors)
	added := c.appendLength(call)
	write := c.appendElements(call, added, ancestors)
	write.destination = &repackedSlice{missing: prefix.missing}
	if added == 0 {
		return prefix, write
	}
	result := &repackedSlice{missing: prefix.missing}
	for _, view := range prefix.views {
		reuse, allocate := appendBackings(view, added)
		if reuse {
			tail := appendTail(view, added)
			write.destination.views = append(write.destination.views, tail)
			covered := view.coversTrackedTail()
			view.appendedEnd = nil
			if covered {
				view.appendedEnd = call
			}
			view.originalEnd = false
			result.views = append(result.views, c.appendIntoView(view, tail, write, ancestors))
		}
		if allocate {
			write.destination.missing = true
			fresh := c.appendAllocation(call, view, ancestors)
			result.views = append(result.views, c.appendIntoView(fresh, appendTail(fresh, added), write, ancestors))
		}
		if len(result.views) > maxLocalSliceViews {
			result.views = result.views[:maxLocalSliceViews]
			result.missing = true
			write.destination.missing = true
			break
		}
	}
	return result, write
}

func (c *checker) appendPrefix(operand ast.Expr, ancestors []ast.Node) *repackedSlice {
	if prefix, _ := c.repackedSource(operand, ancestors); prefix != nil {
		return prefix
	}
	view := c.appendPrefixView(operand)
	backing := storageBinding{owner: c.storageBindingOwner(operand, ancestors), borrowed: c.borrowedStorage(operand)}
	if backing != (storageBinding{}) && view.maxLength() != 0 {
		slice := operandUnderlying(c.pass.TypesInfo.TypeOf(operand)).(*types.Slice)
		binding := defaultSliceElement(slice.Elem(), backing)
		if view.dynamicLow || view.end == unknownSliceBound {
			binding = c.mergeStorageBinding(binding, storageBinding{}, ancestors, nil)
		}
		view.slots = appendSliceSlots(nil, view.low, minEnd(view.end, view.limit), binding)
	}
	return &repackedSlice{views: []storageSliceView{view}}
}

// A full slice expression can establish the usable capacity of a caller's
// buffer even when its underlying allocation and original length are unknown.
func (c *checker) appendPrefixView(operand ast.Expr) storageSliceView {
	value := c.withoutStorageWrappers(operand)
	if view, ok := value.(*ast.SliceExpr); ok {
		base := &repackedSlice{views: []storageSliceView{c.appendPrefixView(view.X)}}
		return c.repackedView(base, view).views[0]
	}
	bounds := c.sliceLengthForBinding(operand)
	length, limit := bounds.length, bounds.capacity
	switch shape := compositeShape(c.pass.TypesInfo.TypeOf(operand)).(type) {
	case *types.Array:
		length, limit = shape.Len(), shape.Len()
	case *types.Slice:
		if length == 0 && c.freshStorageReplacement(operand) {
			limit = 0
		}
	}
	return storageSliceView{storageSliceSpan: storageSliceSpan{origin: value, end: length, limit: limit}}
}

func (c *checker) appendLength(call *ast.CallExpr) int64 {
	if count := c.appendCount(call); count != nil {
		if length, ok := constant.Int64Val(count); ok {
			return length
		}
	}
	if call.Ellipsis.IsValid() {
		return c.sliceLength(call.Args[1])
	}
	return unknownSliceBound
}

func appendBackings(view storageSliceView, added int64) (reuse, allocate bool) {
	if added == 0 {
		return true, false
	}
	// An empty spread can retain a zero-capacity prefix, but that path
	// has no accessible slots. All elements of the result are fresh slots.
	if !view.dynamicLow && view.limit == view.low {
		return false, true
	}
	if added > 0 && view.endsAtBackingLimit {
		return false, true
	}
	if !view.dynamicLow && view.end != unknownSliceBound && view.limit != unknownSliceBound && added != unknownSliceBound {
		if added > view.limit-view.end {
			return false, true
		}
		if !view.dynamicLimit {
			return true, false
		}
	}
	return true, true
}

func (c *checker) appendBorrowed(call *ast.CallExpr) storageReach {
	borrowed := c.borrowedStorage(call.Args[0])
	if borrowed == storageLocal {
		return storageLocal
	}
	switch c.appendBackingReach(call) {
	case storageLocal:
		return storageLocal
	case storagePossiblyBorrowed:
		return storagePossiblyBorrowed
	default:
		return borrowed
	}
}

// Classify a result's reach into the original backing independently of who owns it.
func (c *checker) appendBackingReach(call *ast.CallExpr) storageReach {
	operand := call.Args[0]
	added := c.appendLength(call)
	prefix, _ := c.repackedSource(operand, nil)
	if prefix == nil {
		prefix = &repackedSlice{views: []storageSliceView{c.appendPrefixView(operand)}}
	}
	reuse, allocate := prefix.missing, prefix.missing
	for _, view := range prefix.views {
		canReuse, canAllocate := appendBackings(view, added)
		reuse, allocate = reuse || canReuse, allocate || canAllocate
	}
	if !reuse {
		return storageLocal
	}
	if allocate {
		return storagePossiblyBorrowed
	}
	return storageBorrowed
}

func (c *checker) appendElements(call *ast.CallExpr, added int64, ancestors []ast.Node) sliceWrite {
	if call.Ellipsis.IsValid() {
		return c.sliceCopyWrite(nil, call.Args[1], ancestors)
	}
	source := storageSliceView{storageSliceSpan: storageSliceSpan{end: added, limit: added}}
	for index, argument := range call.Args[1:] {
		binding := c.memberStorageReplacement(argument, ancestors)
		source.slots = appendSliceSlots(source.slots, int64(index), int64(index)+1, binding)
	}
	return sliceWrite{
		kind: sliceCopy, source: &repackedSlice{views: []storageSliceView{source}},
		element: c.sliceMemberInView(source, sliceRead{count: unknownSliceBound}, nil, ancestors),
	}
}

func appendTail(view storageSliceView, added int64) storageSliceView {
	tail := storageSliceView{storageSliceSpan: storageSliceSpan{
		origin: view.origin, low: view.end, end: unknownSliceBound, limit: view.limit,
	}}
	if view.dynamicLow || view.end == unknownSliceBound {
		tail.low, tail.dynamicLow = view.low, true
	} else if added != unknownSliceBound {
		tail.end = view.end + added
	}
	return tail
}

func (c *checker) appendIntoView(view, tail storageSliceView, write sliceWrite, ancestors []ast.Node) storageSliceView {
	covered := view.originalEnd || view.appendedEnd != nil && !view.wrotePastLength
	view, _ = c.sliceViewAfterWrite(view, write, []storageSliceView{tail}, false, ancestors)
	view.end = tail.end
	view.endsAtBackingLimit = false
	if covered {
		view.wrotePastLength = false // The added slots lie within the new length.
	}
	return view
}

func (c *checker) appendAllocation(call *ast.CallExpr, prefix storageSliceView, ancestors []ast.Node) storageSliceView {
	source := &repackedSlice{views: []storageSliceView{prefix}}
	view := storageSliceView{storageSliceSpan: storageSliceSpan{
		origin: call, end: repackedLength(source), limit: unknownSliceBound, originalEnd: true,
	}}
	write := sliceWrite{
		kind: sliceCopy, source: source,
		element: c.sliceMemberInView(prefix, sliceRead{count: unknownSliceBound}, nil, ancestors),
	}
	view, _ = c.sliceViewAfterWrite(view, write, []storageSliceView{view}, false, ancestors)
	return view
}
