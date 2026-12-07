package domainconstruct

import (
	"cmp"
	"go/ast"
	"go/types"
	"iter"
	"slices"
)

// Consecutive slots with the same element binding share a range, including
// when a protected slice of unknown length supplies the elements.
type sliceSlotRange struct {
	start, end int64 // An unknown end leaves the range open.
	binding    storageBinding
}

func (c *checker) projectedMember(value ast.Expr) (storageBinding, bool) {
	if binding, found := c.projectedCopiedMember(value); found {
		return binding, true
	}
	binding, slot, _ := c.projectedSliceMember(value, nil)
	return binding, slot != nil
}

func (c *checker) projectedSliceMember(value ast.Expr, ancestors []ast.Node) (storageBinding, *ast.IndexExpr, ownership) {
	slot, path := c.sliceMemberPath(value)
	if slot == nil {
		return storageBinding{}, nil, ownership{}
	}
	slice, owner := c.repackedSource(slot.X, ancestors)
	if slice == nil {
		return storageBinding{}, nil, ownership{}
	}
	read := sliceRead{count: unknownSliceBound}
	if offset, fixed := c.fixedStorageIndex(slot); fixed {
		read.offset, read.count = offset, 1
	}
	var fallback storageBinding
	if slice.missing {
		// The untracked alternative can be caller backing, even if every
		// tracked slot holds an independent value.
		fallback = defaultSliceElement(c.pass.TypesInfo.TypeOf(value), storageBinding{owner: owner, borrowed: c.borrowedStorage(slot.X)})
	}
	return c.sliceMemberAcrossViews(slice, read, path, fallback, ancestors), slot, owner
}

func (c *checker) sliceMemberPath(value ast.Expr) (*ast.IndexExpr, []int64) {
	base, path := c.copiedMemberPath(value)
	if slot, ok := c.withoutStorageWrappers(base).(*ast.IndexExpr); ok {
		if _, slice := operandUnderlying(c.pass.TypesInfo.TypeOf(slot.X)).(*types.Slice); slice {
			return slot, path
		}
	}
	return nil, nil
}

func (c *checker) sliceMemberAcrossViews(slice *repackedSlice, read sliceRead, path []int64, fallback storageBinding, ancestors []ast.Node) storageBinding {
	selected := fallback
	for index, view := range slice.views {
		binding := c.sliceMemberInView(view, read, path, ancestors)
		if index == 0 && !slice.missing {
			selected = binding
		} else {
			selected = c.mergeStorageBinding(selected, binding, ancestors, nil)
		}
	}
	return selected
}

func (c *checker) rangeSliceElement(expression ast.Expr, element types.Type, ancestors []ast.Node) storageBinding {
	if c.emptyTransferOperand(expression) {
		return storageBinding{}
	}
	slice, owner := c.repackedSource(expression, ancestors)
	if slice == nil {
		return storageBinding{owner: c.storageBindingOwner(expression, ancestors), borrowed: c.borrowedStorage(expression)}
	}
	fallback := defaultSliceElement(element, storageBinding{owner: owner, borrowed: c.borrowedStorage(expression)})
	return c.sliceMemberAcrossViews(slice, sliceRead{count: unknownSliceBound}, nil, fallback, ancestors)
}

func defaultSliceElement(element types.Type, binding storageBinding) storageBinding {
	switch shape := operandUnderlying(element); shape.(type) {
	case *types.Struct, *types.Array:
		return storageBinding{copied: copiedStorageWithDefault(shape, binding)}
	default:
		return binding
	}
}

func (c *checker) sliceMemberInView(view storageSliceView, read sliceRead, path []int64, ancestors []ast.Node) storageBinding {
	start, end := view.readBounds(read)
	var result storageBinding
	found, gap := false, false
	next := start
	for _, span := range view.slots {
		if !rangesOverlap(start, end, span.start, span.end) {
			continue
		}
		gap = gap || span.start > next
		next = minEnd(end, span.end)
		member := bindingAtPath(span.binding, path)
		if found {
			result = c.mergeStorageBinding(result, member, ancestors, nil)
		} else {
			result, found = member, true
		}
	}
	if gap || next != end {
		result = c.mergeStorageBinding(result, storageBinding{}, ancestors, nil)
	}
	return result
}

func (c *checker) sliceElementBinding(value ast.Expr, ancestors []ast.Node) storageBinding {
	switch shape := operandUnderlying(c.pass.TypesInfo.TypeOf(value)); shape.(type) {
	case *types.Struct, *types.Array:
		return storageBinding{copied: c.copiedStorageSource(value, shape, ancestors)}
	default:
		return storageBinding{owner: c.storageBindingOwner(value, ancestors), borrowed: c.borrowedStorage(value)}
	}
}

func (c *checker) joinSliceSlots(first, second []sliceSlotRange, ancestors []ast.Node) []sliceSlotRange {
	if slices.Equal(first, second) {
		return first
	}
	bounds := sliceSlotBoundaries(nil, first, 0)
	bounds = sliceSlotBoundaries(bounds, second, 0)
	var joined []sliceSlotRange
	for start, end := range sliceIntervals(bounds) {
		binding := c.mergeStorageBinding(sliceSlotAt(first, start), sliceSlotAt(second, start), ancestors, nil)
		joined = appendSliceSlots(joined, start, end, binding)
	}
	return joined
}

func sliceSlotAt(slots []sliceSlotRange, index int64) storageBinding {
	position, exact := slices.BinarySearchFunc(slots, index, func(span sliceSlotRange, index int64) int {
		return cmp.Compare(span.start, index)
	})
	if exact {
		return slots[position].binding
	}
	if position > 0 {
		span := slots[position-1]
		if span.end == unknownSliceBound || index < span.end {
			return span.binding
		}
	}
	return storageBinding{}
}

func sliceSlotBoundaries(points []int64, slots []sliceSlotRange, shift int64) []int64 {
	for _, span := range slots {
		points = append(points, span.start+shift)
		if span.end != unknownSliceBound {
			points = append(points, span.end+shift)
		}
	}
	return points
}

func appendSliceSlots(slots []sliceSlotRange, start, end int64, binding storageBinding) []sliceSlotRange {
	if binding == (storageBinding{}) {
		return slots
	}
	if last := len(slots) - 1; last >= 0 && slots[last].end == start && slots[last].binding == binding {
		slots[last].end = end
		return slots
	}
	return append(slots, sliceSlotRange{start, end, binding})
}

// A binding can change only at a visible write or slot boundary.
func sliceIntervals(points []int64) iter.Seq2[int64, int64] {
	slices.Sort(points)
	points = slices.Compact(points)
	return func(yield func(int64, int64) bool) {
		for i, start := range points {
			if start < 0 {
				continue
			}
			end := int64(unknownSliceBound)
			if i+1 < len(points) {
				end = points[i+1]
			}
			if !yield(start, end) {
				return
			}
		}
	}
}
