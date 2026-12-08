package domainconstruct

import (
	"go/ast"
	"go/types"
	"slices"
)

type sliceWriteKind uint8

const (
	sliceAssign sliceWriteKind = iota
	sliceFill
	sliceClear
	sliceCopy
)

type sliceWrite struct {
	kind        sliceWriteKind
	destination *repackedSlice
	index       int64
	path        []int64
	row         types.Type
	element     storageBinding
	source      *repackedSlice
	sourceLen   int64
	fillRead    *sliceSlotAddress
	selection   *sliceSlotAddress
}

func (c *checker) sliceWriteBuiltin(call *ast.CallExpr) string {
	if builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin); ok {
		switch builtin.Name() {
		case "copy", "clear":
			return builtin.Name()
		case "append":
			if len(call.Args) >= 2 {
				return builtin.Name()
			}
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
	switch operation {
	case "append":
		c.applyAppend(call, ancestors)
	case "copy":
		c.applySliceCopy(call, ancestors)
	case "clear":
		if slice, _ := c.repackedSource(call.Args[0], ancestors); slice != nil {
			c.applySliceWrite(sliceWrite{destination: slice, kind: sliceClear}, ancestors, nil)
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
	c.applySliceWrite(c.sliceCopyWrite(destination, call.Args[1], ancestors), ancestors, nil)
}

func (c *checker) sliceCopyWrite(destination *repackedSlice, operand ast.Expr, ancestors []ast.Node) sliceWrite {
	source, owner := c.repackedSource(operand, ancestors)
	var length int64
	if source == nil {
		length = c.sliceLength(operand)
		owner = c.storageBindingOwner(operand, ancestors)
	} else {
		length = repackedLength(source)
		if owner.policy == nil {
			owner = c.repackedOwner(source, sliceRead{count: unknownSliceBound}, ancestors)
			if owner.policy == nil {
				owner = c.repackedOwner(source, sliceRead{count: unknownSliceBound}, nil)
			}
		}
	}
	binding := storageBinding{owner: owner, borrowed: c.borrowedStorage(operand)}
	if slice, ok := operandUnderlying(c.pass.TypesInfo.TypeOf(operand)).(*types.Slice); ok {
		binding = defaultSliceElement(slice.Elem(), binding)
	}
	return sliceWrite{kind: sliceCopy, destination: destination, source: source, sourceLen: length, element: binding}
}

func (c *checker) sliceAssignment(destination, source ast.Expr, ancestors []ast.Node, fill *sliceFillReplay) sliceWrite {
	if !ownershipBearingValue(c.pass.TypesInfo.TypeOf(destination)) {
		return sliceWrite{}
	}
	address, root, _ := c.sliceSlotAtExpression(destination, ancestors)
	if root == nil {
		return sliceWrite{}
	}
	kind := sliceAssign
	var read *sliceSlotAddress
	if fill != nil {
		kind = sliceFill
		read = c.fillRead(source, fill, ancestors)
	}
	return sliceWrite{
		kind: kind, destination: address.slice, index: address.index, path: address.path, row: address.row,
		element: c.memberStorageReplacement(source, ancestors), fillRead: read, selection: address.selection,
	}
}

// Descriptors already evaluated on a parallel RHS are aliases of the same
// backing. Update their pending snapshots along with the established bindings.
func (c *checker) applySliceWrite(write sliceWrite, ancestors []ast.Node, pending []storageUpdate) {
	replacements := make(map[*repackedSlice]*repackedSlice)
	var copies map[*copiedStorage]*copiedStorage
	var replace func(*repackedSlice) *repackedSlice
	replace = func(candidate *repackedSlice) *repackedSlice {
		if candidate == nil {
			return nil
		}
		if replacement, ok := replacements[candidate]; ok {
			return replacement
		}
		// A slot can refer back to this backing. Reuse the existing snapshot
		// at that edge instead of repeatedly following the cycle.
		replacements[candidate] = candidate
		replacement := replaceSlotMembers(c.sliceAfterWrite(candidate, write, ancestors), replace, &copies)
		replacements[candidate] = replacement
		return replacement
	}
	for variable, binding := range c.storageAliases {
		if updated := replaceSliceBindings(binding, replace, &copies); updated != binding {
			c.setStorageBinding(variable, updated)
		}
	}
	for call, result := range c.appendResults {
		c.appendResults[call] = replace(result)
	}
	for index := range pending {
		pending[index].binding = replaceSliceBindings(pending[index].binding, replace, &copies)
		pending[index].slice.destination = replace(pending[index].slice.destination)
		pending[index].slice.element = replaceSliceBindings(pending[index].slice.element, replace, &copies)
	}
}

func replaceSlotMembers(slice *repackedSlice, replace func(*repackedSlice) *repackedSlice, copies *map[*copiedStorage]*copiedStorage) *repackedSlice {
	result := slice
	for index, view := range slice.views {
		var slots []sliceSlotRange
		for position, span := range view.slots {
			if updated := replaceSliceBindings(span.binding, replace, copies); updated != span.binding {
				if slots == nil {
					slots = slices.Clone(view.slots)
				}
				slots[position].binding = updated
			}
		}
		if slots != nil {
			if result == slice {
				result = &repackedSlice{views: slices.Clone(slice.views), missing: slice.missing}
			}
			result.views[index].slots = slots
		}
	}
	return result
}

func replaceSliceBindings(binding storageBinding, replace func(*repackedSlice) *repackedSlice, copies *map[*copiedStorage]*copiedStorage) storageBinding {
	binding.repacked = replace(binding.repacked)
	if target := binding.slotAddress; target != nil {
		if slice := replace(target.slice); slice != target.slice {
			address := *target
			address.slice = slice
			binding.slotAddress = &address
		}
	}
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
	if write.selection != nil && candidate != write.destination && !write.destination.missing && len(write.destination.views) > 1 &&
		len(candidate.views)*len(write.destination.views) <= maxLocalSliceViews {
		return c.sliceAfterSelectedWrite(candidate, write, ancestors)
	}

	result := candidate
	for index, view := range candidate.views {
		destinations := write.destination.views
		missing := write.destination.missing
		if candidate == write.destination {
			destinations = destinations[index : index+1]
			missing = false
		}
		if updated, changed := c.sliceViewAfterWrite(view, write, destinations, missing, ancestors); changed {
			if result == candidate {
				result = &repackedSlice{views: slices.Clone(candidate.views), missing: candidate.missing}
			}
			result.views[index] = updated
		}
	}
	return result
}

// Each possible address receives the write on its own path. Keep those
// outcomes together so a read of the whole slice can see a reference that is
// present on every path even when it occupies a different slot on each path.
func (c *checker) sliceAfterSelectedWrite(candidate *repackedSlice, write sliceWrite, ancestors []ast.Node) *repackedSlice {
	var views []storageSliceView
	changed := false
	for _, view := range candidate.views {
		for _, destination := range write.destination.views {
			if view.choice.selection == write.selection && view.choice.target != destination.storageSliceSpan {
				continue
			}
			updated, wrote := c.sliceViewAfterWrite(view, write, []storageSliceView{destination}, false, ancestors)
			updated.choice = sliceSlotChoice{write.selection, destination.storageSliceSpan}
			changed = changed || wrote
			if !slices.ContainsFunc(views, func(other storageSliceView) bool {
				return other.storageSliceSpan == updated.storageSliceSpan && other.choice == updated.choice &&
					other.wrotePastLength == updated.wrotePastLength && slices.Equal(other.slots, updated.slots)
			}) {
				views = append(views, updated)
			}
		}
	}
	if !changed {
		return candidate
	}
	return &repackedSlice{views: views, missing: candidate.missing}
}

func (c *checker) sliceViewAfterWrite(view storageSliceView, write sliceWrite, destinations []storageSliceView, missing bool, ancestors []ast.Node) (storageSliceView, bool) {
	bounds, affected := write.boundaries(view, destinations)
	if !affected {
		return view, false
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
				binding = c.mergeStorageBinding(binding, next, ancestors, nil)
			}
		}
		updated = appendSliceSlots(updated, start, end, binding)
	}
	pastLength := view.wrotePastLength
	if (view.originalEnd || view.appendedEnd != nil) && write.kind != sliceClear {
		pastLength = pastLength || slices.ContainsFunc(destinations, func(destination storageSliceView) bool {
			return destination.origin == view.origin && !destination.originalEnd &&
				(destination.appendedEnd == nil || destination.appendedEnd != view.appendedEnd)
		})
	}
	if pastLength == view.wrotePastLength && slices.Equal(view.slots, updated) {
		return view, false
	}
	view.slots, view.wrotePastLength = updated, pastLength
	return view, true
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
		if write.kind == sliceAssign && write.index != unknownSliceBound {
			start += write.index
			if !destination.dynamicLow {
				end = start + 1
			}
		}
		bounds = append(bounds, start, end)
		if write.fillRead != nil {
			source := write.fillRead.slice.views[0]
			bounds = sliceSlotBoundaries(bounds, source.slots, start-source.low)
		}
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

func (c *checker) slotAfterWrite(prior storageBinding, write sliceWrite, destination storageSliceView, slot int64, ancestors []ast.Node) storageBinding {
	offset := slot - destination.low
	if write.kind == sliceAssign && write.index != unknownSliceBound && !destination.dynamicLow {
		if offset == write.index {
			return replaceDescriptor(prior, write.row, write.path, write.element)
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
			element := write.element
			if write.source != nil {
				element = c.sliceMemberAcrossViews(write.source, sliceRead{count: destination.maxLength()}, nil, element, ancestors)
			}
			return c.mergeStorageBinding(prior, element, ancestors, nil)
		}
		return c.copiedSlotBinding(prior, write, offset, reach, ancestors)
	case sliceAssign:
		return c.mergeStorageBinding(prior, replaceDescriptor(prior, write.row, write.path, write.element), ancestors, nil)
	case sliceFill:
		element := write.element
		if read := write.fillRead; read != nil {
			source := read.slice.views[0]
			element = bindingAtPath(sliceSlotAt(source.slots, source.low+offset), read.path)
		}
		return replaceDescriptor(prior, write.row, write.path, element)
	case sliceClear:
		if reach == notZero || !destination.dynamicLow && destination.coversTrackedTail() {
			return storageBinding{}
		}
	}
	return c.mergeStorageBinding(prior, storageBinding{}, ancestors, nil)
}

// Copies through the original length can populate only slots reached by
// that length. A reslice can expose spare capacity beyond it.
func (view storageSliceView) coversTrackedTail() bool {
	return view.endsAtBackingLimit || (view.originalEnd || view.appendedEnd != nil) && !view.wrotePastLength
}

func (c *checker) copiedSlotBinding(prior storageBinding, write sliceWrite, offset int64, destination truth, ancestors []ast.Node) storageBinding {
	if write.source == nil {
		switch {
		case write.sourceLen == unknownSliceBound:
			return c.mergeStorageBinding(prior, write.element, ancestors, nil)
		case offset >= write.sourceLen:
			return prior
		case destination == unknown:
			return c.mergeStorageBinding(prior, write.element, ancestors, nil)
		default:
			return write.element
		}
	}
	binding := prior
	if write.source.missing {
		binding = c.mergeStorageBinding(prior, write.element, ancestors, nil)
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
				next = c.mergeStorageBinding(prior, next, ancestors, nil)
			}
		}
		if index == 0 && !write.source.missing {
			binding = next
		} else {
			binding = c.mergeStorageBinding(binding, next, ancestors, nil)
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
