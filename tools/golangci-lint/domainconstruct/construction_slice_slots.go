package domainconstruct

import (
	"cmp"
	"go/ast"
	"go/types"
	"iter"
	"slices"
)

// A slot records the references retained by its element. Consecutive slots
// with the same binding share a range, so a copy from a protected slice of
// unknown length can retain evidence without enumerating the allocation.
type sliceSlotBinding struct {
	owner    ownership
	borrowed storageReach
}

type sliceSlotRange struct {
	start, end int64 // An unknown end leaves the range open.
	binding    sliceSlotBinding
}

func (c *checker) sliceElementBinding(value ast.Expr, ancestors []ast.Node) sliceSlotBinding {
	owner := c.storageBindingOwner(value, ancestors)
	if owner.policy == nil {
		switch shape := operandUnderlying(c.pass.TypesInfo.TypeOf(value)); shape.(type) {
		case *types.Struct, *types.Array:
			if copy := c.copiedStorageSource(value, shape, ancestors); copy != nil {
				owner = c.copiedStorageOwner(copy, nil)
			}
		}
	}
	return sliceSlotBinding{owner: owner, borrowed: c.borrowedStorage(value)}
}

func (c *checker) joinSliceSlots(first, second []sliceSlotRange, ancestors []ast.Node) []sliceSlotRange {
	if slices.Equal(first, second) {
		return first
	}
	bounds := sliceSlotBoundaries(nil, first, 0)
	bounds = sliceSlotBoundaries(bounds, second, 0)
	var joined []sliceSlotRange
	for start, end := range sliceIntervals(bounds) {
		binding := c.joinSliceSlot(sliceSlotAt(first, start), sliceSlotAt(second, start), ancestors)
		joined = appendSliceSlots(joined, start, end, binding)
	}
	return joined
}

func (c *checker) joinSliceSlot(first, second sliceSlotBinding, ancestors []ast.Node) sliceSlotBinding {
	return sliceSlotBinding{
		owner:    c.joinOwnership(first.owner, second.owner, ancestors),
		borrowed: joinStorageReach(first.borrowed, second.borrowed),
	}
}

func sliceSlotAt(slots []sliceSlotRange, index int64) sliceSlotBinding {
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
	return sliceSlotBinding{}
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

func appendSliceSlots(slots []sliceSlotRange, start, end int64, binding sliceSlotBinding) []sliceSlotRange {
	if binding == (sliceSlotBinding{}) {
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
