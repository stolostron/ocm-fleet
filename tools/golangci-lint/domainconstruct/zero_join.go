package domainconstruct

import (
	"slices"

	"golang.org/x/tools/go/ssa"
)

// errors.Join is non-nil when at least one element is non-nil. Scan writes,
// rather than allocating one analysis slot per element of a potentially large
// backing array. Unknown mutations invalidate a proof about earlier contents.
func (c *zeroChecker) joinedErrorTruth(value ssa.Value, point flowPoint, context flowContext, values map[ssa.Value]bool) truth {
	if literal, ok := value.(*ssa.Const); ok && literal.IsNil() {
		return isZero
	}
	if view, ok := c.collectionOfIn(value, context); ok {
		return c.collectionElementsTruth(view, point, context, values, nil, make(map[collectionVisit]bool))
	}
	return unknown
}

// collectionElementsTruth reports isZero when every element is zero and
// notZero when at least one element is provably nonzero.
func (c *zeroChecker) collectionElementsTruth(view collectionView, point flowPoint, context flowContext, values map[ssa.Value]bool, covered []elementRange, seen map[collectionVisit]bool) truth {
	view = boundedView(view, context)
	if view.size() == 0 {
		return isZero
	}
	if view.dynamicStart {
		return unknown
	}
	visit := collectionVisit{point, view.storage.root, pathKey(view.storage.path), view.start, view.end, context.cleanup.first}
	if seen[visit] || !c.work.take() {
		return unknown
	}
	seen[visit] = true
	defer delete(seen, visit)
	state := isZero
	checkedSharing := false
	for index := point.index - 1; index >= 0; index-- {
		if !c.work.take() {
			return unknown
		}
		instruction := point.block.Instrs[index]
		if !checkedSharing && storageHandoff(instruction) {
			storage := mutationTarget{view.storage, &elementRange{view.start, view.end}}
			if c.storageAffectedByHandoff(storage, flowPoint{point.block, index + 1}) {
				return unknown
			}
			checkedSharing = true
		}
		if value, ok := instruction.(ssa.Value); ok && value == view.storage.root {
			switch value.(type) {
			case *ssa.Alloc, *ssa.MakeSlice:
				return state
			}
			return unknown
		}
		if store, ok := instruction.(*ssa.Store); ok {
			if destination, ok := c.collectionAddress(store.Addr); ok && destination.root == view.storage.root {
				if len(destination.path) != len(view.storage.path)+1 || !pathPrefix(destination.path, view.storage.path) {
					if storagePathsOverlap(destination.path, view.storage.path) {
						return unknown
					}
					continue
				}
				offset := int64(destination.path[len(view.storage.path)])
				if offset < 0 {
					return unknown
				}
				if offset < view.start || view.end >= 0 && offset >= view.end || rangeCovered(covered, offset, offset+1) {
					continue
				}
				actual := c.valueTruth(store.Val, context, values)
				if actual == notZero {
					// A completed store through the same slice proves its
					// index was in bounds even when the length is dynamic.
					address, indexed := store.Addr.(*ssa.IndexAddr)
					if offset < view.guaranteedEnd() || indexed && address.X == view.value {
						return notZero
					}
					state = unknown
				}
				if actual == unknown {
					state = unknown
				}
				if !c.work.charge(len(covered) + 1) {
					return unknown
				}
				covered = coverRange(covered, offset, offset+1)
			} else {
				target := mutationTarget{view.storage, &elementRange{view.start, view.end}}
				before := flowPoint{point.block, index}
				if c.mayReferenceStorage(store.Addr, target, before, make(map[ssa.Value]bool)) ||
					c.mayReferenceStorage(store.Val, target, before, make(map[ssa.Value]bool)) {
					return unknown
				}
			}
		}
		if _, scheduled := instruction.(*ssa.Defer); scheduled {
			continue
		}
		if call, ok := instruction.(ssa.CallInstruction); ok {
			builtin, builtinCall := call.Common().Value.(*ssa.Builtin)
			if builtinCall && (builtin.Name() == "len" || builtin.Name() == "cap") || typeOnlyCall(call.Common()) {
				continue
			}
			_, synchronous := instruction.(*ssa.Call)
			if synchronous && builtinCall && builtin.Name() == "clear" {
				if target, ok := c.collectionOfIn(call.Common().Args[0], context); ok && sameStorage(target.storage, view.storage) {
					target = boundedView(target, context)
					if target.size() == 0 || !rangesOverlap(target.start, target.possibleEnd(), view.start, view.end) {
						continue
					}
					if target.dynamicStart {
						return unknown
					}
					coversKnownRange := view.end >= 0 && target.start <= view.start && target.guaranteedEnd() >= view.end
					sameUnboundedRange := view.end < 0 && target.start == view.start &&
						(target.value != nil && target.value == view.value ||
							target.lengthBase == view.lengthBase && sameLength(target.length, view.length))
					if coversKnownRange || sameUnboundedRange {
						return state
					}
					if end := target.guaranteedEnd(); end >= 0 {
						if rangesOverlap(end, target.possibleEnd(), view.start, view.end) {
							return unknown
						}
						if !c.work.charge(len(covered) + 1) {
							return unknown
						}
						covered = coverRange(covered, target.start, end)
						continue
					}
				}
			}
			if builtinCall {
				if builtin.Name() == "copy" || builtin.Name() == "append" || builtin.Name() == "clear" {
					target := mutationTarget{view.storage, &elementRange{view.start, view.end}}
					before := flowPoint{point.block, index}
					if destination, known := c.builtinWriteView(call.Common()); known {
						if c.collectionMayReference(destination, target, before, make(map[ssa.Value]bool)) {
							return unknown
						}
					} else if c.mayReferenceStorage(call.Common().Args[0], target, before, make(map[ssa.Value]bool)) {
						return unknown
					}
				}
			} else if c.collectionMutation(call.Common(), view, flowPoint{point.block, index}) != mutationReadOnly {
				return unknown
			}
		}
		if rangeCovered(covered, view.start, view.end) {
			return state
		}
	}
	if len(point.block.Preds) == 0 {
		return unknown
	}
	merged, found := unknown, false
	for index, predecessor := range point.block.Preds {
		edge := c.edgeContext(context, point.block, index)
		if !edge.possible {
			continue
		}
		earlierView := view
		if length, local := view.length.(ssa.Instruction); local && length.Block() != nil &&
			point.block.Dominates(predecessor) && point.block.Dominates(length.Block()) {
			// Keep the bounds already established for the observed slice. The
			// earlier iteration's header cannot establish any further bounds.
			earlierView.length, earlierView.value = nil, nil
		}
		actual := c.collectionElementsTruth(earlierView, flowPoint{predecessor, len(predecessor.Instrs)}, edge, values, slices.Clone(covered), seen)
		if found && actual != merged {
			return unknown
		}
		merged, found = actual, true
	}
	if merged == isZero && state == unknown {
		return unknown
	}
	return merged
}
