package domainconstruct

import (
	"go/ast"
	"go/types"
	"maps"
	"slices"
)

type sliceWriteKind uint8

const (
	sliceAssign sliceWriteKind = iota
	sliceClear
	sliceCopy
)

type sliceWrite struct {
	kind        sliceWriteKind
	destination *repackedSlice
	index       int64
	owner       ownership
	source      *repackedSlice
	sourceLen   int64
}

func (c *checker) applyAssignedSliceCopies(values []ast.Expr, ancestors []ast.Node) {
	for _, value := range values {
		if call, ok := ast.Unparen(value).(*ast.CallExpr); ok {
			if builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin); ok && builtin.Name() == "copy" {
				c.applySliceCopy(call, ancestors)
			}
		}
	}
}

func (c *checker) applySliceCopy(call *ast.CallExpr, ancestors []ast.Node) {
	if !c.copyMayWrite(call) {
		return
	}
	destination, _ := c.repackedSource(call.Args[0], ancestors)
	if destination == nil {
		return
	}
	source, _ := c.repackedSource(call.Args[1], ancestors)
	c.applySliceWrite(sliceWrite{
		kind: sliceCopy, destination: destination, source: source, sourceLen: c.sliceLength(call.Args[1]),
		owner: c.storageBindingOwner(call.Args[1], ancestors),
	}, ancestors, nil)
}

// Descriptors already evaluated on a parallel RHS are aliases of the same
// backing. Update their pending snapshots along with the established bindings.
func (c *checker) applySliceWrite(write sliceWrite, ancestors []ast.Node, pending []storageUpdate) {
	replacements := make(map[*repackedSlice]*repackedSlice)
	replace := func(candidate *repackedSlice) *repackedSlice {
		if candidate == nil {
			return nil
		}
		if replacement, ok := replacements[candidate]; ok {
			return replacement
		}
		replacement := c.sliceAfterWrite(candidate, write, ancestors)
		replacements[candidate] = replacement
		return replacement
	}
	var copies map[*copiedStorage]*copiedStorage
	for variable, binding := range c.storageAliases {
		if updated := replaceSliceBindings(binding, replace, &copies); updated != binding {
			c.setStorageBinding(variable, updated)
		}
	}
	for index := range pending {
		pending[index].binding = replaceSliceBindings(pending[index].binding, replace, &copies)
		pending[index].slice = replace(pending[index].slice)
	}
}

func replaceSliceBindings(binding storageBinding, replace func(*repackedSlice) *repackedSlice, copies *map[*copiedStorage]*copiedStorage) storageBinding {
	binding.repacked = replace(binding.repacked)
	copy := binding.copied
	if copy == nil || len(copy.members) == 0 {
		return binding
	}
	if updated := (*copies)[copy]; updated != nil {
		binding.copied = updated
		return binding
	}
	for index, member := range copy.members {
		if updated := replaceSliceBindings(member, replace, copies); updated != member {
			binding.copied = binding.copied.withMember(index, updated)
		}
	}
	if *copies == nil {
		*copies = make(map[*copiedStorage]*copiedStorage)
	}
	(*copies)[copy] = binding.copied
	return binding
}

func (c *checker) sliceAfterWrite(candidate *repackedSlice, write sliceWrite, ancestors []ast.Node) *repackedSlice {
	result := candidate
	for index, view := range candidate.views {
		destinations := write.destination.views
		missing := write.destination.missing
		if candidate == write.destination {
			destinations = destinations[index : index+1]
			missing = false
		}
		var updated map[int64]ownership
		update := func(slot int64) {
			prior := view.slots[slot]
			var owner ownership
			if missing {
				owner = prior
			}
			for index, destination := range destinations {
				next := prior
				if view.origin == destination.origin {
					next = c.slotAfterWrite(prior, write, destination, slot, ancestors)
				}
				if index == 0 && !missing {
					owner = next
				} else {
					owner = c.joinOwnership(owner, next, ancestors)
				}
			}
			if owner == prior {
				return
			}
			if updated == nil {
				updated = make(map[int64]ownership, len(view.slots)+1)
				maps.Copy(updated, view.slots)
			}
			if owner.policy == nil {
				delete(updated, slot)
			} else {
				updated[slot] = owner
			}
		}
		// Iterate sparse tracked slots and offsets supplied by the write. The
		// amount of work stays independent of the collection's declared size.
		for slot := range view.slots {
			update(slot)
		}
		for _, destination := range destinations {
			if destination.origin != view.origin {
				continue
			}
			switch write.kind {
			case sliceAssign:
				update(destination.low + write.index)
			case sliceCopy:
				if write.source != nil {
					for _, source := range write.source.views {
						for slot := range source.slots {
							if slot >= source.low {
								update(destination.low + slot - source.low)
							}
						}
					}
				}
			}
		}
		if updated != nil {
			if result == candidate {
				result = &repackedSlice{views: slices.Clone(candidate.views), missing: candidate.missing}
			}
			result.views[index].slots = updated
		}
	}
	return result
}

func (c *checker) slotAfterWrite(prior ownership, write sliceWrite, destination storageSliceView, slot int64, ancestors []ast.Node) ownership {
	offset := slot - destination.low
	if write.kind == sliceAssign {
		if offset == write.index {
			return write.owner
		}
		return prior
	}
	reach := destination.elementReach(offset)
	if reach == isZero {
		return prior
	}
	var owner ownership
	if write.kind == sliceCopy {
		owner, reach = c.copiedSlotOwner(prior, write, offset, reach, ancestors)
	}
	switch reach {
	case isZero:
		return prior
	case unknown:
		return c.joinOwnership(prior, owner, ancestors)
	default:
		return owner
	}
}

func (c *checker) copiedSlotOwner(prior ownership, write sliceWrite, offset int64, destination truth, ancestors []ast.Node) (ownership, truth) {
	if write.source == nil {
		switch {
		case write.sourceLen == unknownSliceBound:
			return write.owner, unknown
		case offset >= write.sourceLen:
			return ownership{}, isZero
		default:
			return write.owner, destination
		}
	}
	var owner ownership
	if write.source.missing {
		owner = c.joinOwnership(prior, write.owner, ancestors)
	}
	for index, source := range write.source.views {
		next := prior
		if reach := source.elementReach(offset); reach != isZero {
			next = source.slots[source.low+offset]
			if destination == unknown || reach == unknown {
				next = c.joinOwnership(prior, next, ancestors)
			}
		}
		if index == 0 && !write.source.missing {
			owner = next
		} else {
			owner = c.joinOwnership(owner, next, ancestors)
		}
	}
	return owner, notZero // Each source alternative has accounted for a skipped write.
}

func (view storageSliceView) elementReach(offset int64) truth {
	if slot := view.low + offset; offset >= 0 && (view.limit == unknownSliceBound || slot < view.limit) {
		if view.end == unknownSliceBound {
			return unknown
		}
		if slot < view.end {
			return notZero
		}
	}
	return isZero
}
