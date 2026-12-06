package domainconstruct

import (
	"go/ast"
	"go/types"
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
	element     sliceSlotBinding
	source      *repackedSlice
	sourceLen   int64
}

func (c *checker) sliceWriteBuiltin(call *ast.CallExpr) string {
	if builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin); ok {
		switch builtin.Name() {
		case "copy", "clear":
			return builtin.Name()
		}
	}
	return ""
}

// Finish checking and applying each call before evaluating its sibling.
// Deferred calls still check the operands at registration.
func (c *checker) finishSliceCall(call *ast.CallExpr, ancestors []ast.Node) {
	operation := c.sliceWriteBuiltin(call)
	if operation == "" {
		return
	}
	c.checkCallTransfers(call, ancestors)
	if len(ancestors) != 0 {
		switch statement := ancestors[len(ancestors)-1].(type) {
		case *ast.DeferStmt:
			if statement.Call == call {
				return
			}
		case *ast.GoStmt:
			if statement.Call == call {
				return
			}
		}
	}
	if operation == "copy" {
		c.applySliceCopy(call, ancestors)
	} else if slice, _ := c.repackedSource(call.Args[0], ancestors); slice != nil {
		c.applySliceWrite(sliceWrite{destination: slice, kind: sliceClear}, ancestors, nil)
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
	operand := call.Args[1]
	source, _ := c.repackedSource(operand, ancestors)
	owner := c.sliceElementsOwner(operand, unknownSliceBound, false, ancestors)
	if owner.policy == nil {
		owner = c.sliceElementsOwner(operand, unknownSliceBound, false, nil)
	}
	c.applySliceWrite(sliceWrite{
		kind: sliceCopy, destination: destination, source: source, sourceLen: c.sliceLength(operand),
		element: sliceSlotBinding{owner: owner, borrowed: c.borrowedStorage(operand)},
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
		bounds, affected := write.boundaries(view, destinations)
		if !affected {
			continue
		}
		var updated []sliceSlotRange
		for start, end := range sliceIntervals(bounds) {
			prior := sliceSlotAt(view.slots, start)
			binding := prior
			for index, destination := range destinations {
				next := prior
				if view.origin == destination.origin {
					next = c.slotAfterWrite(prior, write, destination, start, ancestors)
				}
				if index == 0 && !missing {
					binding = next
				} else {
					binding = c.joinSliceSlot(binding, next, ancestors)
				}
			}
			updated = appendSliceSlots(updated, start, end, binding)
		}
		if !slices.Equal(view.slots, updated) {
			if result == candidate {
				result = &repackedSlice{views: slices.Clone(candidate.views), missing: candidate.missing}
			}
			result.views[index].slots = updated
		}
	}
	return result
}

// Include all boundaries where a slot's old binding, the destination coverage,
// or the copied source binding can change.
func (write sliceWrite) boundaries(view storageSliceView, destinations []storageSliceView) ([]int64, bool) {
	var bounds []int64
	affected := false
	for _, destination := range destinations {
		if destination.origin != view.origin {
			continue
		}
		affected = true
		start := destination.low
		end := minEnd(destination.end, destination.limit)
		if write.kind == sliceAssign {
			start += write.index
			if !destination.dynamicLow {
				end = start + 1
			}
		}
		bounds = append(bounds, start, end)
		if write.kind != sliceCopy || destination.dynamicLow {
			continue
		}
		if write.source == nil && write.sourceLen != unknownSliceBound {
			bounds = append(bounds, start+write.sourceLen)
		}
		if write.source != nil {
			for _, source := range write.source.views {
				if sourceEnd := minEnd(source.limit, source.end); sourceEnd != unknownSliceBound {
					bounds = append(bounds, start+sourceEnd-source.low)
				}
				if !source.dynamicLow {
					bounds = sliceSlotBoundaries(bounds, source.slots, start-source.low)
				}
			}
		}
	}
	return sliceSlotBoundaries(bounds, view.slots, 0), affected
}

func (c *checker) slotAfterWrite(prior sliceSlotBinding, write sliceWrite, destination storageSliceView, slot int64, ancestors []ast.Node) sliceSlotBinding {
	offset := slot - destination.low
	if write.kind == sliceAssign && !destination.dynamicLow {
		if offset == write.index {
			return write.element
		}
		return prior
	}
	reach := destination.elementReach(offset)
	if reach == isZero || write.kind == sliceAssign && offset < write.index {
		return prior
	}
	switch write.kind {
	case sliceCopy:
		if destination.dynamicLow {
			return c.joinSliceSlot(prior, write.element, ancestors)
		}
		return c.copiedSlotBinding(prior, write, offset, reach, ancestors)
	case sliceAssign:
		return c.joinSliceSlot(prior, write.element, ancestors)
	case sliceClear:
		if reach == notZero {
			return sliceSlotBinding{}
		}
	}
	return c.joinSliceSlot(prior, sliceSlotBinding{}, ancestors)
}

func (c *checker) copiedSlotBinding(prior sliceSlotBinding, write sliceWrite, offset int64, destination truth, ancestors []ast.Node) sliceSlotBinding {
	if write.source == nil {
		switch {
		case write.sourceLen == unknownSliceBound:
			return c.joinSliceSlot(prior, write.element, ancestors)
		case offset >= write.sourceLen:
			return prior
		case destination == unknown:
			return c.joinSliceSlot(prior, write.element, ancestors)
		default:
			return write.element
		}
	}
	binding := prior
	if write.source.missing {
		binding = c.joinSliceSlot(prior, write.element, ancestors)
	}
	for index, source := range write.source.views {
		next := prior
		if reach := source.elementReach(offset); reach != isZero {
			if source.dynamicLow {
				next = write.element
			} else {
				next = sliceSlotAt(source.slots, source.low+offset)
			}
			if destination == unknown || reach == unknown {
				next = c.joinSliceSlot(prior, next, ancestors)
			}
		}
		if index == 0 && !write.source.missing {
			binding = next
		} else {
			binding = c.joinSliceSlot(binding, next, ancestors)
		}
	}
	return binding
}

func (view storageSliceView) elementReach(offset int64) truth {
	end := minEnd(view.limit, view.end)
	if offset < 0 || end != unknownSliceBound && view.low+offset >= end {
		return isZero
	}
	if view.dynamicLow || view.end == unknownSliceBound {
		return unknown
	}
	return notZero
}
