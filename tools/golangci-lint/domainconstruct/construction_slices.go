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
		if variable, member := c.copiedMemberAssignment(value); variable != nil {
			if copy := c.storageAliases[variable].copied; copy != nil {
				return copy.repacked[member], copy.memberOwner(member)
			}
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

// A selected slot follows only the reference stored in it. A handoff of a
// descriptor can reach the backing slots up to capacity.
func (c *checker) repackedAccessOwner(slice *repackedSlice, index *ast.IndexExpr, ancestors []ast.Node) ownership {
	var result ownership
	for i, view := range slice.views {
		var owner ownership
		if index != nil {
			if offset, fixed := c.fixedStorageIndex(index); fixed {
				owner = view.slots[view.low+offset]
			}
		}
		if index == nil || c.sliceBound(index.Index, unknownSliceBound) == unknownSliceBound {
			limit := view.limit
			if index != nil {
				limit = view.end
			}
			first := int64(0)
			for slot, candidate := range view.slots {
				if slot >= view.low && (limit == unknownSliceBound || slot < limit) &&
					!c.approved(candidate.policy, ancestors) &&
					(owner.policy == nil || owner.possible && !candidate.possible || owner.possible == candidate.possible && slot < first) {
					first, owner = slot, candidate
				}
			}
			if index != nil && owner.policy != nil {
				owner.possible = true
			}
		}
		if owner.policy != nil && c.approved(owner.policy, ancestors) {
			owner = ownership{}
		}
		if i == 0 && !slice.missing {
			result = owner
		} else {
			result = c.joinOwnership(result, owner, ancestors)
		}
	}
	return result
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

// A store through a selected descriptor writes through every reaching choice
// of that descriptor. Other aliases only get a definite replacement if every
// choice of the destination reaches the same slot in their backing storage.
func (c *checker) replaceRepackedSlot(slice *repackedSlice, index int64, owner ownership, ancestors []ast.Node) {
	replacements := make(map[*repackedSlice]*repackedSlice)
	replace := func(candidate *repackedSlice) *repackedSlice {
		if candidate == nil {
			return nil
		}
		if replacement, ok := replacements[candidate]; ok {
			return replacement
		}
		replacement := c.sliceAfterStore(candidate, slice, index, owner, ancestors)
		replacements[candidate] = replacement
		return replacement
	}
	for variable, original := range c.storageAliases {
		binding := original
		binding.repacked = replace(binding.repacked)
		if binding.copied != nil {
			for member, candidate := range binding.copied.repacked {
				if updated := replace(candidate); updated != candidate {
					binding.copied = binding.copied.withRepackedMember(member, updated, binding.copied.memberOwner(member))
				}
			}
		}
		if binding != original {
			c.setStorageBinding(variable, binding)
		}
	}
}

func (c *checker) sliceAfterStore(candidate, destination *repackedSlice, index int64, owner ownership, ancestors []ast.Node) *repackedSlice {
	var result *repackedSlice
	for i, view := range candidate.views {
		var updated map[int64]ownership
		record := func(slot int64) {
			hits := 0
			for _, target := range destination.views {
				if view.origin == target.origin && target.writesSlot(index, slot) {
					hits++
				}
			}
			if candidate == destination {
				hits = 0
				if view.writesSlot(index, slot) {
					hits = len(destination.views)
				}
			}
			if hits == 0 {
				return
			}
			replacement := owner
			if hits < len(destination.views) || destination.missing && candidate != destination {
				replacement = c.joinOwnership(view.slots[slot], owner, ancestors)
			}
			previous := view.slots
			if updated != nil {
				previous = updated
			}
			if previous[slot] == replacement {
				return
			}
			if updated == nil {
				updated = make(map[int64]ownership, len(view.slots)+1)
				maps.Copy(updated, view.slots)
			}
			if replacement.policy == nil {
				delete(updated, slot)
			} else {
				updated[slot] = replacement
			}
		}
		if index == wholeStorageCopy {
			for slot := range view.slots {
				record(slot)
			}
		} else {
			for _, target := range destination.views {
				if target.origin == view.origin {
					record(target.low + index)
				}
			}
		}
		if updated != nil {
			if result == nil {
				result = &repackedSlice{views: slices.Clone(candidate.views), missing: candidate.missing}
			}
			result.views[i].slots = updated
		}
	}
	if result == nil {
		return candidate
	}
	return result
}

func (s storageSliceSpan) writesSlot(index, slot int64) bool {
	if index == wholeStorageCopy {
		return slot >= s.low && s.end != unknownSliceBound && slot < s.end
	}
	return slot == s.low+index
}
