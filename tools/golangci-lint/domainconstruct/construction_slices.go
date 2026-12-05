package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/types"
	"maps"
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
	slots map[int64]ownership // Indices relative to the backing allocation.
}

type storageSliceSpan struct {
	origin          ast.Expr
	low, end, limit int64
}

func (c *checker) repackedSource(value ast.Expr, ancestors []ast.Node) (*repackedSlice, ownership) {
	switch value := c.withoutStorageWrappers(value).(type) {
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.ObjectOf(value).(*types.Var)
		binding := c.storageAliases[variable]
		return binding.repacked, binding.owner
	case *ast.SelectorExpr, *ast.IndexExpr:
		if binding, found := c.projectedCopiedMember(value); found {
			return binding.repacked, binding.owner
		}
	case *ast.StarExpr:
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
	case *ast.CompositeLit, *ast.CallExpr:
		return c.repackedAllocation(value, ancestors), ownership{}
	}
	return nil, ownership{}
}

func (c *checker) repackedAllocation(expression ast.Expr, ancestors []ast.Node) *repackedSlice {
	slice, ok := operandUnderlying(c.pass.TypesInfo.TypeOf(expression)).(*types.Slice)
	if !ok || !referenceBearingValue(slice.Elem()) {
		return nil
	}
	view := storageSliceView{storageSliceSpan: storageSliceSpan{origin: expression}}
	switch value := expression.(type) {
	case *ast.CompositeLit:
		index := int64(0)
		for _, element := range value.Elts {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				index, _ = constant.Int64Val(c.pass.TypesInfo.Types[pair.Key].Value)
				element = pair.Value
			}
			if owner := c.storageBindingOwner(element, ancestors); owner.policy != nil {
				if view.slots == nil {
					view.slots = make(map[int64]ownership)
				}
				view.slots[index] = owner
			}
			index++
			view.end = max(view.end, index)
		}
		view.limit = view.end
	case *ast.CallExpr:
		builtin, ok := expressionObject(c.pass.TypesInfo, value.Fun).(*types.Builtin)
		if !ok || builtin.Name() != "make" || len(value.Args) < 2 {
			return nil
		}
		view.end = c.sliceBound(value.Args[1], unknownSliceBound)
		view.limit = view.end
		if len(value.Args) == 3 {
			view.limit = c.sliceBound(value.Args[2], unknownSliceBound)
		}
	}
	return &repackedSlice{views: []storageSliceView{view}}
}

func (c *checker) repackedView(base *repackedSlice, expression *ast.SliceExpr) *repackedSlice {
	low := c.sliceBound(expression.Low, 0)
	if low == unknownSliceBound {
		return nil
	}
	view := &repackedSlice{views: slices.Clone(base.views), missing: base.missing}
	for index := range view.views {
		part := &view.views[index]
		part.end = c.absoluteSliceBound(part.low, expression.High, part.end)
		part.limit = c.absoluteSliceBound(part.low, expression.Max, part.limit)
		part.low += low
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
func (c *checker) sliceElementsOwner(value ast.Expr, count int64, oneElement bool, ancestors []ast.Node) ownership {
	if count == 0 || c.emptyTransferOperand(value) {
		return ownership{}
	}
	if slice, owner := c.repackedSource(value, ancestors); slice != nil {
		if owner.policy != nil && !c.approved(owner.policy, ancestors) {
			return owner
		}
		return c.repackedOwner(slice, sliceRead{count: count, oneElement: oneElement}, ancestors)
	}
	return c.unapprovedOwner(c.storageReferenceExpression(value), ancestors)
}

func (c *checker) repackedAccessOwner(slice *repackedSlice, index *ast.IndexExpr, ancestors []ast.Node) ownership {
	if index == nil {
		return c.repackedOwner(slice, sliceRead{count: unknownSliceBound, capacity: true}, ancestors)
	}
	offset, fixed := c.fixedStorageIndex(index)
	if !fixed {
		return c.repackedOwner(slice, sliceRead{count: unknownSliceBound, oneElement: true}, ancestors)
	}
	return c.repackedOwner(slice, sliceRead{offset: offset, count: 1}, ancestors)
}

type sliceRead struct {
	offset     int64
	count      int64
	capacity   bool
	oneElement bool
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
	start := view.low + read.offset
	end := view.limit
	lengthKnown := read.capacity || view.end != unknownSliceBound
	if !read.capacity && lengthKnown {
		end = view.end
	}
	if read.count != unknownSliceBound {
		end = minEnd(end, start+read.count)
	}
	var owner ownership
	var first, definitelyOwned int64
	for slot, candidate := range view.slots {
		if slot < start || end != unknownSliceBound && slot >= end || c.approved(candidate.policy, ancestors) {
			continue
		}
		if !candidate.possible {
			definitelyOwned++
		}
		if owner.policy == nil || owner.possible && !candidate.possible || owner.possible == candidate.possible && slot < first {
			first, owner = slot, candidate
		}
	}
	if owner.policy != nil && (!lengthKnown || read.oneElement && (end == unknownSliceBound || definitelyOwned < end-start)) {
		owner.possible = true
	}
	return owner
}

// The largest known length is sufficient to bound the source prefix of copy.
// If the destination is untracked, an explicit fixed reslice still has a
// known length.
func (c *checker) sliceLength(expression ast.Expr) int64 {
	switch value := c.withoutStorageWrappers(expression).(type) {
	case *ast.SliceExpr:
		if high := c.sliceBound(value.High, unknownSliceBound); high != unknownSliceBound {
			if low := c.sliceBound(value.Low, 0); low != unknownSliceBound {
				return high - low
			}
		}
	case *ast.CallExpr:
		if builtin, ok := expressionObject(c.pass.TypesInfo, value.Fun).(*types.Builtin); ok && builtin.Name() == "make" && len(value.Args) >= 2 {
			return c.sliceBound(value.Args[1], unknownSliceBound)
		}
	}
	if slice, _ := c.repackedSource(expression, nil); slice != nil && !slice.missing {
		var length int64
		for _, view := range slice.views {
			if view.end == unknownSliceBound {
				return unknownSliceBound
			}
			length = max(length, view.end-view.low)
		}
		return length
	}
	return unknownSliceBound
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
	}
	return merged
}

func (c *checker) joinSliceSlots(first, second map[int64]ownership, ancestors []ast.Node) map[int64]ownership {
	if maps.Equal(first, second) {
		return first
	}
	merged := maps.Clone(first)
	if merged == nil {
		merged = make(map[int64]ownership, len(second))
	}
	for slot, owner := range first {
		merged[slot] = c.joinOwnership(owner, second[slot], ancestors)
	}
	for slot, owner := range second {
		if _, exists := first[slot]; !exists {
			merged[slot] = c.joinOwnership(ownership{}, owner, ancestors)
		}
	}
	return merged
}
