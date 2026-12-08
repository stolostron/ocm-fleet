package domainconstruct

import (
	"cmp"
	"go/ast"
	"go/constant"
	"go/types"
	"slices"
)

const (
	unknownSliceBound  = -1
	maxLocalSliceViews = 16
)

// Aliases that had equal views on each incoming edge keep the same descriptor
// identity after a join. A later store through either alias is then definite.
type sliceJoins map[[2]*repackedSlice]*repackedSlice

// Each view identifies outer backing storage and its bounds. A slot holds
// evidence about the reference stored there. Copying or slicing a descriptor
// does not copy its slots. Snapshots are immutable so branch joins can compare
// reaching values and a parallel assignment can evaluate sources before stores.
type repackedSlice struct {
	views   []storageSliceView
	missing bool
}

type storageSliceView struct {
	storageSliceSpan
	choice          sliceSlotChoice
	slots           []sliceSlotRange // Indices relative to the backing allocation.
	wrotePastLength bool             // An extended view may have populated spare capacity.
}

type storageSliceSpan struct {
	origin             ast.Expr
	low, end, limit    int64
	dynamicLow         bool          // low is the earliest possible beginning.
	dynamicLimit       bool          // limit can be an upper bound on the reachable capacity.
	originalEnd        bool          // The view ends at the initial length, or addresses a slot within it.
	appendedEnd        *ast.CallExpr // The append length covers the previously populated slots.
	endsAtBackingLimit bool          // An unknown length reaches the original allocation's end.
}

type sliceLengthFact struct {
	length, maxLength int64
	capacity          int64
	tracked           bool
}

func (c *checker) repackedSource(value ast.Expr, ancestors []ast.Node) (*repackedSlice, ownership) {
	switch value := c.withoutStorageWrappers(value).(type) {
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.ObjectOf(value).(*types.Var)
		binding := c.storageAliases[variable]
		return binding.repacked, binding.owner
	case *ast.SelectorExpr, *ast.IndexExpr:
		if binding, found := c.projectedMember(value); found {
			return binding.repacked, binding.owner
		}
	case *ast.StarExpr:
		if binding, found := c.projectedMember(value); found {
			return binding.repacked, binding.owner
		}
		targets := c.descriptorBinding(value.X).descriptors
		if targets != nil && len(targets.targets) == 1 && !targets.mayPointElsewhere {
			binding := c.descriptorStorage(targets.targets[0])
			return binding.repacked, binding.owner
		}
	case *ast.SliceExpr:
		base, owner := c.repackedSource(value.X, ancestors)
		if base != nil {
			return c.repackedView(base, value), owner
		}
	case *ast.TypeAssertExpr:
		if value.Type != nil {
			if _, slice := operandUnderlying(c.pass.TypesInfo.TypeOf(value.Type)).(*types.Slice); slice {
				return c.repackedSource(value.X, ancestors)
			}
		}
	case *ast.CallExpr:
		info := c.pass.TypesInfo
		if len(value.Args) == 1 && info.Types[value.Fun].IsType() && interfaceValueType(info.TypeOf(value)) {
			return c.repackedSource(value.Args[0], ancestors)
		}
		return c.repackedAllocation(value, ancestors), ownership{}
	case *ast.CompositeLit:
		return c.repackedAllocation(value, ancestors), ownership{}
	}
	return nil, ownership{}
}

func (c *checker) repackedAllocation(expression ast.Expr, ancestors []ast.Node) *repackedSlice {
	slice, ok := operandUnderlying(c.pass.TypesInfo.TypeOf(expression)).(*types.Slice)
	if !ok || !ownershipBearingValue(slice.Elem()) {
		return nil
	}
	view := storageSliceView{storageSliceSpan: storageSliceSpan{origin: expression, originalEnd: true}}
	switch value := expression.(type) {
	case *ast.CompositeLit:
		index := int64(0)
		for _, element := range value.Elts {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				index, _ = constant.Int64Val(c.pass.TypesInfo.Types[pair.Key].Value)
				element = pair.Value
			}
			if binding := c.memberStorageReplacement(element, ancestors); binding != (storageBinding{}) {
				view.slots = append(view.slots, sliceSlotRange{index, index + 1, binding})
			}
			index++
			view.end = max(view.end, index)
		}
		slices.SortFunc(view.slots, func(first, second sliceSlotRange) int {
			return cmp.Compare(first.start, second.start)
		})
		view.limit = view.end
	case *ast.CallExpr:
		if source := c.sliceCloneOperand(value); source != nil {
			view.limit = unknownSliceBound // Clone may reserve additional empty capacity.
			clone := &repackedSlice{views: []storageSliceView{view}}
			write := c.sliceCopyWrite(clone, source, ancestors)
			clone.views[0].end = write.sourceLen
			return c.sliceAfterWrite(clone, write, ancestors)
		}
		builtin, ok := expressionObject(c.pass.TypesInfo, value.Fun).(*types.Builtin)
		if !ok || len(value.Args) < 2 {
			return nil
		}
		if builtin.Name() == "append" {
			return c.repackedAppend(value, ancestors)
		}
		if builtin.Name() != "make" {
			return nil
		}
		view.end = c.sliceBound(value.Args[1], unknownSliceBound)
		view.limit = view.end
		view.endsAtBackingLimit = len(value.Args) == 2
		if len(value.Args) == 3 {
			view.limit = c.sliceBound(value.Args[2], unknownSliceBound)
		}
	}
	return &repackedSlice{views: []storageSliceView{view}}
}

func (c *checker) sliceCloneOperand(call *ast.CallExpr) ast.Expr {
	if function, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Func); ok &&
		function.Pkg() != nil && function.Pkg().Path() == "slices" && function.Name() == "Clone" && len(call.Args) == 1 {
		return call.Args[0]
	}
	return nil
}

func (c *checker) repackedView(base *repackedSlice, expression *ast.SliceExpr) *repackedSlice {
	low := c.sliceBound(expression.Low, 0)
	view := &repackedSlice{views: slices.Clone(base.views), missing: base.missing}
	for index := range view.views {
		part := &view.views[index]
		if expression.High != nil || expression.Max != nil {
			part.originalEnd = false
			part.appendedEnd = nil
			part.endsAtBackingLimit = false
		}
		if !part.dynamicLow {
			part.end = c.absoluteSliceBound(part.low, expression.High, part.end)
		} else if expression.High != nil {
			// A relative high bound on a dynamically shifted view does not
			// identify an absolute endpoint.
			part.end = part.limit
		}
		if expression.Max != nil {
			limit := c.absoluteSliceBound(part.low, expression.Max, unknownSliceBound)
			part.dynamicLimit = part.dynamicLow || limit == unknownSliceBound
			if !part.dynamicLow {
				part.limit = minEnd(part.limit, limit)
			}
		}
		if low == unknownSliceBound {
			part.dynamicLow = true
		} else {
			part.low += low
		}
	}
	return view
}

func (c *checker) absoluteSliceBound(low int64, expression ast.Expr, fallback int64) int64 {
	if expression == nil {
		return fallback
	}
	if offset := c.sliceBound(expression, unknownSliceBound); offset != unknownSliceBound {
		return low + offset
	}
	return unknownSliceBound
}

func (c *checker) sliceBound(expression ast.Expr, fallback int64) int64 {
	if expression == nil {
		return fallback
	}
	if value := c.pass.TypesInfo.Types[expression].Value; value != nil && value.Kind() == constant.Int {
		if index, ok := constant.Int64Val(value); ok {
			return index
		}
	}
	return unknownSliceBound
}

// An element operation uses the available length, optionally truncated to a
// fixed prefix. Handing off the slice descriptor reaches up to its capacity.
func (c *checker) sliceElementsOwner(value ast.Expr, count int64, ancestors []ast.Node) ownership {
	if count == 0 || c.emptyTransferOperand(value) {
		return ownership{}
	}
	if slice, owner := c.repackedSource(value, ancestors); slice != nil {
		if owner.policy != nil && !c.approved(owner.policy, ancestors) {
			return owner
		}
		return c.repackedOwner(slice, sliceRead{count: count}, ancestors)
	}
	return c.unapprovedOwner(c.storageReferenceExpression(value), ancestors)
}

func (c *checker) repackedAccessOwner(slice *repackedSlice, ancestors []ast.Node) ownership {
	return c.repackedOwner(slice, sliceRead{count: unknownSliceBound, capacity: true}, ancestors)
}

type sliceRead struct {
	offset   int64
	count    int64
	capacity bool
}

func (c *checker) repackedOwner(slice *repackedSlice, read sliceRead, ancestors []ast.Node) ownership {
	var result ownership
	for index, view := range slice.views {
		owner := c.sliceViewOwner(view, read, ancestors)
		if index == 0 && !slice.missing {
			result = owner
		} else {
			result = c.joinOwnership(result, owner, ancestors)
		}
	}
	return result
}

func (c *checker) sliceViewOwner(view storageSliceView, read sliceRead, ancestors []ast.Node) ownership {
	start, end := view.readBounds(read)
	var owner ownership
	for _, span := range view.slots {
		if !rangesOverlap(start, end, span.start, span.end) {
			continue
		}
		candidate := c.bindingOwner(span.binding, ancestors)
		if candidate.policy == nil {
			continue
		}
		if read.capacity && view.dynamicLimit && (view.end == unknownSliceBound || max(start, span.start) >= view.end) {
			candidate.possible = true
		}
		if owner.policy == nil || owner.possible && !candidate.possible {
			owner = candidate
		}
	}
	if owner.policy != nil && (view.dynamicLow || !read.capacity && view.end == unknownSliceBound) {
		owner.possible = true
	}
	return owner
}

func (view storageSliceView) readBounds(read sliceRead) (int64, int64) {
	start := view.low + read.offset
	end := view.limit
	if !read.capacity {
		end = minEnd(end, view.end)
	}
	if read.count != unknownSliceBound && !view.dynamicLow {
		end = minEnd(end, start+read.count)
	}
	return start, end
}

func (c *checker) sliceLength(expression ast.Expr) int64 {
	return c.sliceLengthForBinding(expression).length
}

// A length bound limits the elements a copy can read even when the backing
// storage is borrowed. The exact length determines whether it must copy.
func (c *checker) sliceLengthForBinding(expression ast.Expr) sliceLengthFact {
	bounds := fixedSliceLength(unknownSliceBound)
	switch value := c.withoutStorageWrappers(expression).(type) {
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.ObjectOf(value).(*types.Var)
		if bound := c.storageAliases[variable].length; bound.tracked {
			return bound
		}
	case *ast.SelectorExpr, *ast.IndexExpr:
		if binding, found := c.projectedMember(value); found && binding.length.tracked {
			return binding.length
		}
	case *ast.SliceExpr:
		arrayLength := int64(unknownSliceBound)
		if array, ok := compositeShape(c.pass.TypesInfo.TypeOf(value.X)).(*types.Array); ok {
			arrayLength = array.Len()
		}
		high := c.sliceBound(value.High, arrayLength)
		low := c.sliceBound(value.Low, 0)
		limit := c.sliceBound(value.Max, arrayLength)
		if value.Max == nil && arrayLength == unknownSliceBound && low != unknownSliceBound {
			limit = c.sliceLengthForBinding(value.X).capacity
		}
		if low != unknownSliceBound && limit != unknownSliceBound {
			bounds.capacity = limit - low
		}
		if c.emptyTransferOperand(expression) {
			bounds.length, bounds.maxLength = 0, 0
			return bounds
		}
		if high != unknownSliceBound && low != unknownSliceBound {
			bounds.length, bounds.maxLength = high-low, high-low
			return bounds
		}
		if limit := minEnd(high, limit); limit != unknownSliceBound {
			bounds.maxLength = limit - max(low, 0)
		}
	case *ast.CallExpr:
		if source := c.sliceCloneOperand(value); source != nil {
			bounds := c.sliceLengthForBinding(source)
			bounds.capacity = unknownSliceBound
			return bounds
		}
		if builtin, ok := expressionObject(c.pass.TypesInfo, value.Fun).(*types.Builtin); ok && builtin.Name() == "make" && len(value.Args) >= 2 {
			return fixedSliceLength(c.sliceBound(value.Args[1], unknownSliceBound))
		}
	}
	if expression != nil && c.emptyTransferOperand(expression) {
		bounds.length, bounds.maxLength = 0, 0
		return bounds
	}
	slice, _ := c.repackedSource(expression, nil)
	if length := repackedLength(slice); length != unknownSliceBound {
		return fixedSliceLength(length)
	}
	if slice != nil && !slice.missing {
		maxLength := int64(0)
		for _, view := range slice.views {
			length := view.maxLength()
			if length == unknownSliceBound {
				return bounds
			}
			maxLength = max(maxLength, length)
		}
		bounds.maxLength = minEnd(bounds.maxLength, maxLength)
	}
	return bounds
}

func fixedSliceLength(length int64) sliceLengthFact {
	return sliceLengthFact{length: length, maxLength: length, capacity: unknownSliceBound, tracked: true}
}

func (view storageSliceView) maxLength() int64 {
	if end := minEnd(view.end, view.limit); end != unknownSliceBound {
		return max(0, end-view.low)
	}
	return unknownSliceBound
}

func repackedLength(slice *repackedSlice) int64 {
	if slice == nil || slice.missing {
		return unknownSliceBound
	}
	length := slice.views[0].end - slice.views[0].low
	for _, view := range slice.views {
		if view.dynamicLow || view.end == unknownSliceBound || view.end-view.low != length {
			return unknownSliceBound
		}
	}
	return length
}

func (c *checker) mergeRepackedSlices(first, second *repackedSlice, ancestors []ast.Node, joined *sliceJoins) *repackedSlice {
	if first == second {
		return first
	}
	if joined != nil {
		key := [2]*repackedSlice{first, second}
		if existing := (*joined)[key]; existing != nil {
			return existing
		}
		result := c.joinSliceViews(first, second, ancestors)
		if *joined == nil {
			*joined = make(sliceJoins)
		}
		(*joined)[key] = result
		return result
	}
	return c.joinSliceViews(first, second, ancestors)
}

func (c *checker) joinSliceViews(first, second *repackedSlice, ancestors []ast.Node) *repackedSlice {
	if first == nil {
		first, second = second, first
	}
	merged := &repackedSlice{views: slices.Clone(first.views), missing: first.missing || second == nil}
	if second == nil {
		return merged
	}
	merged.missing = merged.missing || second.missing
	for _, incoming := range second.views {
		index := slices.IndexFunc(merged.views, func(view storageSliceView) bool {
			return view.storageSliceSpan == incoming.storageSliceSpan
		})
		if index < 0 {
			if len(merged.views) == maxLocalSliceViews {
				merged.missing = true
				continue
			}
			merged.views = append(merged.views, incoming)
			continue
		}
		merged.views[index].slots = c.joinSliceSlots(merged.views[index].slots, incoming.slots, ancestors)
		merged.views[index].wrotePastLength = merged.views[index].wrotePastLength || incoming.wrotePastLength
		if merged.views[index].choice != incoming.choice {
			merged.views[index].choice = sliceSlotChoice{}
		}
	}
	return merged
}
