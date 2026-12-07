package domainconstruct

import (
	"go/constant"
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

type mutationTarget struct {
	address
	elements *elementRange
}

type mutationQuery struct {
	call       *ssa.CallCommon
	point      flowPoint
	root       ssa.Value
	path       string
	elements   elementRange
	collection bool
}

// Mutation reachability is shared by scalar and collection flow. Reachable
// storage may change, but passing its address never proves initialization.
func (c *zeroChecker) callMayMutate(call *ssa.CallCommon, storage address, point flowPoint) bool {
	return c.callMutation(call, storage, point) != mutationReadOnly
}

func (c *zeroChecker) callMutation(call *ssa.CallCommon, storage address, point flowPoint) mutationKind {
	return c.mutationIn(call, mutationTarget{address: storage}, point)
}

func (c *zeroChecker) collectionMutation(call *ssa.CallCommon, view collectionView, point flowPoint) mutationKind {
	return c.mutationIn(call, mutationTarget{view.storage, &elementRange{view.start, view.end}}, point)
}

func (c *zeroChecker) mutationIn(call *ssa.CallCommon, storage mutationTarget, point flowPoint) mutationKind {
	if _, builtin := call.Value.(*ssa.Builtin); builtin || typeOnlyCall(call) {
		// Collection operations are handled by their range-aware flow rules.
		// Copying a pointer element does not mutate its pointee.
		return mutationReadOnly
	}
	// Reachability depends on immutable SSA and contracts, not on branch facts.
	// Do not cache while a recursive collection lookup has an incomplete origin.
	if len(c.locating) != 0 {
		return c.findMutation(call, storage, point)
	}
	query := mutationQuery{call: call, point: point, root: storage.root, path: pathKey(storage.path)}
	if storage.elements != nil {
		query.collection, query.elements = true, *storage.elements
	}
	if kind, found := c.mutations[query]; found {
		return kind
	}
	kind := c.findMutation(call, storage, point)
	if c.work.exhausted() {
		return mutationUnknown
	}
	if c.mutations == nil {
		c.mutations = make(map[mutationQuery]mutationKind)
	}
	c.mutations[query] = kind
	return kind
}

func (c *zeroChecker) findMutation(call *ssa.CallCommon, storage mutationTarget, point flowPoint) mutationKind {
	if _, global := storage.root.(*ssa.Global); global || c.writesThroughPublication(call, storage, point) {
		return mutationUnknown
	}
	seen := make(map[ssa.Value]bool)
	if c.mayReferenceStorage(call.Value, storage, point, seen) {
		return mutationUnknown
	}
	kind := mutationReadOnly
	lastWrite := 0
	fact := c.callContract(call)
	offset := callArgumentIndex(call, 0)
	for index, argument := range call.Args {
		if c.mayReferenceStorage(argument, storage, point, seen) {
			parameter := fact.effectForParameter(index - offset)
			effect := parameter.Kind
			if parameter.LocalStorageOnly && borrowedRoot(storage.root) {
				effect = mutationUnknown
			}
			if effect == mutationReadOnly {
				continue
			}
			target, exact := c.collectionAddress(argument)
			if !exact || storage.elements != nil || !sameStorage(target, storage.address) || slices.Contains(target.path, -1) {
				effect = mutationUnknown
			}
			if effect != mutationUnknown && index-offset == -1 && !exactMethodReceiver(call, argument) {
				effect = mutationUnknown
			}
			if effect == mutationUnknown {
				return mutationUnknown
			}
			// All remaining writes reach this exact slot. Their order matters
			// when the caller passes the same address to several parameters.
			if parameter.LastWrite > lastWrite {
				kind, lastWrite = effect, parameter.LastWrite
			}
		}
	}
	return kind
}

func (c *zeroChecker) writesThroughPublication(call *ssa.CallCommon, storage mutationTarget, before flowPoint) bool {
	sites := c.publications[storage.root]
	if len(sites) == 0 {
		return false
	}
	writes := c.globalIndirectWrites[call.StaticCallee()]
	if len(writes) == 0 {
		return false
	}
	for _, site := range sites {
		if !c.work.take() {
			return false
		}
		if site.global.root == nil || !site.storage.overlapsTarget(storage) {
			continue
		}
		for _, write := range writes {
			if !c.work.take() {
				return false
			}
			if !sameStorage(write.slot, site.global) {
				continue
			}
			if target, known := site.publishedWrite(write); known && target.overlapsTarget(storage) && c.publicationReachesCall(site, before) {
				return true
			}
		}
	}
	return false
}

func (c *zeroChecker) publicationReachesCall(site slotPublication, before flowPoint) bool {
	if !c.publicationMayPrecede(site, before) {
		return false
	}
	// A write on the dominator chain after the publication replaces its slot
	// on every incoming path. Conditional replacements leave the route possible.
	for block := before.block; block != nil && site.point.block.Dominates(block); block = block.Idom() {
		start, end := 0, len(block.Instrs)
		if block == before.block {
			end = before.index
		}
		if block == site.point.block {
			start = site.point.index + 1
		}
		for index := start; index < end; index++ {
			if !c.work.take() {
				return false
			}
			if store, ok := block.Instrs[index].(*ssa.Store); ok {
				if slot, direct := directGlobalSlot(store.Addr); direct && slot.root == site.global.root &&
					pathPrefix(site.global.path, slot.path) {
					return false
				}
			}
		}
	}
	return true
}

// Translate the callee's indexes in the published view to its backing array.
func (site slotPublication) publishedWrite(write globalIndirectWrite) (mutationTarget, bool) {
	view := site.storage
	if view.elements == nil {
		view.path = append(slices.Clone(view.path), write.path...)
		view.elements = write.elements
		return view, true
	}
	if site.dynamicStart {
		return view, true
	}
	if write.elements != nil {
		start := view.elements.start + write.elements.start
		end := minEnd(view.elements.end, endFromCount(view.elements.start, write.elements.end))
		view.elements = &elementRange{start, end}
		return view, end < 0 || start < end
	}
	if write.path[0] < 0 {
		return view, true
	}
	index := view.elements.start + int64(write.path[0])
	if view.elements.end >= 0 && index >= view.elements.end {
		return mutationTarget{}, false
	}
	path := append(slices.Clone(view.path), int(index))
	return mutationTarget{address: address{view.root, append(path, write.path[1:]...)}}, true
}

func exactMethodReceiver(call *ssa.CallCommon, argument ssa.Value) bool {
	if call.Signature().Recv() != nil {
		return true
	}
	// A method expression can pass an outer value to a thunk that then
	// projects the embedded receiver.
	if method := callObject(call); method != nil {
		if receiver := method.Type().(*types.Signature).Recv(); receiver != nil {
			return types.Identical(receiver.Type(), argument.Type())
		}
	}
	return false
}

func (c *zeroChecker) mayReferenceStorage(value ssa.Value, storage mutationTarget, point flowPoint, seen map[ssa.Value]bool) bool {
	if !c.work.take() {
		return true
	}
	if value == nil {
		return false
	}
	// Treat unsafe.Pointer as opaque, including when a call returns it.
	if _, scalar := value.Type().Underlying().(*types.Basic); scalar {
		return false
	}
	if target, ok := c.collectionAddress(value); ok && storage.overlaps(target) {
		return true
	}
	if seen[value] {
		return false
	}
	seen[value] = true
	defer delete(seen, value)
	// SSA represents unsafe pointer casts with Convert. Writes through these
	// casts are outside the scope of this walk.
	switch value := value.(type) {
	case *ssa.MakeClosure:
		for _, binding := range value.Bindings {
			if c.mayReferenceStorage(binding, storage, point, seen) {
				return true
			}
		}
	case *ssa.MakeInterface:
		return c.mayReferenceStorage(value.X, storage, point, seen)
	case *ssa.ChangeInterface:
		return c.mayReferenceStorage(value.X, storage, point, seen)
	case *ssa.ChangeType:
		return c.mayReferenceStorage(value.X, storage, point, seen)
	case *ssa.MakeMap:
		return c.mapEntriesMayReference(value, nil, storage, point, point, seen)
	case *ssa.MakeChan:
		return c.channelMaySupplyReference(value, storage, point, point, seen)
	case *ssa.Lookup:
		if referenceValueType(value.Type()) {
			return c.mapMaySupplyReference(value.X, value.Index, storage, instructionPoint(value), point, seen)
		}
	case *ssa.Slice:
		if view, ok := c.collectionOf(value); ok {
			view.end = view.capacity.max
			return c.collectionMayReference(view, storage, point, seen)
		}
		return c.mayReferenceStorage(value.X, storage, point, seen)
	case *ssa.Field:
		if origin := c.projectedReference(value.X, []int{value.Field}, make(map[valueVisit]bool), nil); origin != nil {
			return c.mayReferenceStorage(origin, storage, point, seen)
		}
	case *ssa.UnOp:
		if value.Op == token.MUL {
			if _, scalar := value.Type().Underlying().(*types.Basic); scalar {
				return false
			}
			if location, ok := c.collectionAddress(value.X); ok {
				return c.memoryMayReference(location, value.Type(), storage, instructionPoint(value), point, seen)
			}
		}
		if value.Op == token.ARROW && referenceValueType(value.Type()) {
			return c.receiveMayReference(value.X, value, storage, point, seen)
		}
	case *ssa.Phi:
		for _, incoming := range value.Edges {
			if c.mayReferenceStorage(incoming, storage, point, seen) {
				return true
			}
		}
	case *ssa.TypeAssert:
		if referenceValueType(value.Type()) {
			return c.mayReferenceStorage(value.X, storage, point, seen)
		}
	case *ssa.Extract:
		if referenceValueType(value.Type()) {
			switch tuple := value.Tuple.(type) {
			case *ssa.Call:
				if c.mayReferenceStorage(tuple, storage, point, seen) {
					return true
				}
			case *ssa.TypeAssert:
				if value.Index == 0 {
					return c.mayReferenceStorage(tuple.X, storage, point, seen)
				}
			case *ssa.Lookup:
				if value.Index == 0 {
					return c.mapMaySupplyReference(tuple.X, tuple.Index, storage, instructionPoint(tuple), point, seen)
				}
			case *ssa.Next:
				if iteration, ok := tuple.Iter.(*ssa.Range); ok && !tuple.IsString {
					return c.mapMaySupplyReference(iteration.X, nil, storage, instructionPoint(tuple), point, seen)
				}
			case *ssa.UnOp:
				if tuple.Op == token.ARROW && value.Index == 0 {
					return c.receiveMayReference(tuple.X, tuple, storage, point, seen)
				}
			case *ssa.Select:
				// The first two components are the selected state and receive
				// status. The remaining components count only receive states.
				result := value.Index - 2
				for _, state := range tuple.States {
					if !c.work.take() {
						return true
					}
					if state.Dir != types.RecvOnly {
						continue
					}
					if result == 0 {
						return c.receiveMayReference(state.Chan, tuple, storage, point, seen)
					}
					result--
				}
			}
		}
	case *ssa.Call:
		if unsafeBuiltin(&value.Call) {
			return false
		}
		if builtin, ok := value.Call.Value.(*ssa.Builtin); ok && builtin.Name() == "append" {
			if view, known := c.collectionOf(value); known && view.storage.root == value {
				view.end = view.capacity.max
				return c.collectionMayReference(view, storage, point, seen)
			}
		}
		// A reference result can retain arguments or captures of its factory.
		if _, closure := value.Call.Value.(*ssa.MakeClosure); closure {
			_, tuple := value.Type().(*types.Tuple)
			if (tuple || referenceValueType(value.Type())) && c.mayReferenceStorage(value.Call.Value, storage, point, seen) {
				return true
			}
		}
		for _, argument := range value.Call.Args {
			if c.mayReferenceStorage(argument, storage, point, seen) {
				return true
			}
		}
	}
	if view, ok := c.collectionOf(value); ok {
		if _, slice := value.Type().Underlying().(*types.Slice); slice {
			view.end = view.capacity.max
		}
		if c.collectionMayReference(view, storage, point, seen) {
			return true
		}
	}
	if pointer, ok := value.Type().Underlying().(*types.Pointer); ok {
		if location, ok := c.collectionAddress(value); ok {
			return c.memoryMayReference(location, pointer.Elem(), storage, point, point, seen)
		}
	}
	return false
}

func (c *zeroChecker) mapMaySupplyReference(mapping, key ssa.Value, storage mutationTarget, before, use flowPoint, seen map[ssa.Value]bool) bool {
	for {
		switch value := mapping.(type) {
		case *ssa.MakeMap:
			return c.mapEntriesMayReference(value, key, storage, before, use, seen)
		case *ssa.ChangeType:
			if !c.work.take() {
				return true
			}
			mapping = value.X
		default:
			return false
		}
	}
}

// A lookup takes its value from a possible write or helper call before the
// lookup, including writes through a converted map. A map passed directly can
// expose the keys as well as the values.
func (c *zeroChecker) mapEntriesMayReference(mapping ssa.Value, key ssa.Value, storage mutationTarget, before, use flowPoint, seen map[ssa.Value]bool) bool {
	for _, reference := range *mapping.Referrers() {
		if !c.work.take() {
			return true
		}
		switch reference := reference.(type) {
		case *ssa.ChangeType:
			if reference.X == mapping && c.mapEntriesMayReference(reference, key, storage, before, use, seen) {
				return true
			}
		case *ssa.Call:
			if c.callMaySupplyReference(reference, mapping, storage, before, use, seen) {
				return true
			}
		case *ssa.MapUpdate:
			if reference.Map != mapping || differentMapKeys(key, reference.Key) || !c.instructionMayPrecede(reference, before) {
				continue
			}
			if c.mayReferenceStorage(reference.Value, storage, use, seen) ||
				key == nil && c.mayReferenceStorage(reference.Key, storage, use, seen) {
				return true
			}
		}
	}
	return false
}

// Follow values sent to a directly resolved local channel before the receive,
// including references passed to a helper together with that channel.
// The retrieved value retains that reference at its later use. Several sends
// on the same channel are all candidates without modeling FIFO or scheduling.
func (c *zeroChecker) receiveMayReference(value ssa.Value, receive ssa.Instruction, storage mutationTarget, use flowPoint, seen map[ssa.Value]bool) bool {
	for {
		alias, ok := value.(*ssa.ChangeType)
		if !ok {
			break
		}
		if !c.work.take() {
			return true
		}
		value = alias.X
	}
	channel, known := value.(*ssa.MakeChan)
	if !known {
		return false
	}
	return c.channelMaySupplyReference(channel, storage, instructionPoint(receive), use, seen)
}

func (c *zeroChecker) channelMaySupplyReference(channel ssa.Value, storage mutationTarget, before, use flowPoint, seen map[ssa.Value]bool) bool {
	for _, reference := range *channel.Referrers() {
		if !c.work.take() {
			return true
		}
		if call, ok := reference.(*ssa.Call); ok && c.callMaySupplyReference(call, channel, storage, before, use, seen) {
			return true
		}
		switch write := reference.(type) {
		case *ssa.ChangeType:
			if write.X == channel && c.channelMaySupplyReference(write, storage, before, use, seen) {
				return true
			}
		case *ssa.Send:
			if write.Chan == channel && c.instructionMayPrecede(write, before) &&
				c.mayReferenceStorage(write.X, storage, use, seen) {
				return true
			}
		case *ssa.Select:
			if !c.instructionMayPrecede(write, before) {
				continue
			}
			for _, state := range write.States {
				if !c.work.take() {
					return true
				}
				if state.Dir == types.SendOnly && state.Chan == channel &&
					c.mayReferenceStorage(state.Send, storage, use, seen) {
					return true
				}
			}
		}
	}
	return false
}

func (c *zeroChecker) callMaySupplyReference(call *ssa.Call, container ssa.Value, storage mutationTarget, before, use flowPoint, seen map[ssa.Value]bool) bool {
	common := call.Common()
	if _, builtin := common.Value.(*ssa.Builtin); builtin || typeOnlyCall(common) || !c.instructionMayPrecede(call, before) {
		return false
	}
	fact, offset := c.callContract(common), callArgumentIndex(common, 0)
	for index, argument := range common.Args {
		if argument == container && fact.effectForParameter(index-offset).Kind != mutationReadOnly {
			for _, input := range common.Args {
				if input != container && c.mayReferenceStorage(input, storage, use, seen) {
					return true
				}
			}
			if closure, ok := common.Value.(*ssa.MakeClosure); ok {
				return c.mayReferenceStorage(closure, storage, use, seen)
			}
			break
		}
	}
	return false
}

func (c *zeroChecker) instructionMayPrecede(instruction ssa.Instruction, point flowPoint) bool {
	return instruction.Block() == point.block && instructionPoint(instruction).index < point.index ||
		c.blockReachedFromPredecessors(instruction.Block(), point.block.Preds) != isZero
}

func differentMapKeys(first, second ssa.Value) bool {
	left, leftConstant := first.(*ssa.Const)
	right, rightConstant := second.(*ssa.Const)
	return leftConstant && rightConstant && left.Value != nil && right.Value != nil &&
		left.Value.Kind() == right.Value.Kind() && !constant.Compare(left.Value, token.EQL, right.Value)
}

func referenceValueType(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Pointer, *types.Slice, *types.Map, *types.Interface, *types.Signature, *types.Chan:
		return true
	}
	return false
}

func (c *zeroChecker) memoryMayReference(location address, t types.Type, storage mutationTarget, point, use flowPoint, seen map[ssa.Value]bool) bool {
	if !c.work.take() {
		return true
	}
	if array, ok := t.Underlying().(*types.Array); ok {
		view := collectionView{storage: location, element: array.Elem(), end: array.Len()}
		return c.collectionMayReferenceAt(view, storage, point, use, seen, make(map[collectionVisit]bool))
	}
	if structure, ok := t.Underlying().(*types.Struct); ok {
		for index := range structure.NumFields() {
			child := address{location.root, append(slices.Clone(location.path), index)}
			if c.memoryMayReference(child, structure.Field(index).Type(), storage, point, use, seen) {
				return true
			}
		}
		return false
	}
	if referenceValueType(t) {
		_, pointer := t.Underlying().(*types.Pointer)
		_, allocated := location.root.(*ssa.Alloc)
		// Direct local pointer slots can have several explicit origins.
		// Walking alternatives for every field would consume the budget for
		// the surrounding aggregate.
		localPointerSlot := pointer && allocated && len(location.path) == 0
		references := c.storedReferences(location, point, localPointerSlot)
		for origin := range references.origins {
			if c.mayReferenceStorage(origin, storage, use, seen) {
				return true
			}
		}
		if references.value != nil {
			// A partial list of local origins cannot prove disjointness.
			return localPointerSlot && !references.complete
		}
		if borrowedRoot(location.root) {
			// An intervening borrowed write can make the origin uncertain
			// without ruling out the most recent write to this exact slot.
			for index := point.index - 1; index >= 0; index-- {
				if !c.work.take() {
					return true
				}
				if store, ok := point.block.Instrs[index].(*ssa.Store); ok {
					if target, known := c.collectionAddress(store.Addr); known && sameStorage(target, location) {
						return c.mayReferenceStorage(store.Val, storage, use, seen)
					}
				}
			}
		}
	}
	return false
}

// Walk stored elements rather than enumerating an array's declared length.
// Variadic calls and append commonly package output pointers as []any.
func (c *zeroChecker) collectionMayReference(view collectionView, storage mutationTarget, point flowPoint, values map[ssa.Value]bool) bool {
	return c.collectionMayReferenceAt(view, storage, point, point, values, make(map[collectionVisit]bool))
}

// Walk backwards to find the stored values, then follow their references at
// the original use. An older slice header can still reach newer contents.
func (c *zeroChecker) collectionMayReferenceAt(view collectionView, storage mutationTarget, point, use flowPoint, values map[ssa.Value]bool, seen map[collectionVisit]bool) bool {
	if view.size() == 0 {
		return false
	}
	if !c.work.take() {
		return true
	}
	view.end = view.possibleEnd()
	if view.storage.root != storage.root && borrowedRoot(view.storage.root) && borrowedRoot(storage.root) {
		return true
	}
	if view.storage.root == storage.root && pathPrefix(storage.path, view.storage.path) {
		if len(storage.path) == len(view.storage.path) {
			if storage.elements == nil || rangesOverlap(view.start, view.end, storage.elements.start, storage.elements.end) {
				return true
			}
		} else {
			index := int64(storage.path[len(view.storage.path)])
			if index < 0 || index >= view.start && (view.end < 0 || index < view.end) {
				return true
			}
		}
	}
	visit := collectionVisit{point: point, root: view.storage.root, path: pathKey(view.storage.path), start: view.start, end: view.end}
	if seen[visit] {
		return false
	}
	seen[visit] = true
	// A failed reachability search stays failed for this query. Removing it on
	// return would revisit every path through a sequence of control-flow joins.
	// Dynamic indexes leave possible writes in the backing range. A fixed slot
	// still keeps its latest visible write, even when the view has a dynamic start.
	written := make(map[string]bool)
	var cleared []elementRange
	for index := point.index - 1; index >= 0; index-- {
		if !c.work.take() {
			return true
		}
		instruction := point.block.Instrs[index]
		if call, ok := instruction.(*ssa.Call); ok {
			common := call.Common()
			if builtin, ok := common.Value.(*ssa.Builtin); ok {
				switch builtin.Name() {
				case "clear":
					if destination, known := c.collectionOf(common.Args[0]); known && !destination.dynamicStart &&
						sameStorage(destination.storage, view.storage) {
						if end := destination.guaranteedEnd(); end > destination.start && rangesOverlap(view.start, view.end, destination.start, end) {
							if !c.work.charge(len(cleared)) {
								return true
							}
							cleared = coverRange(cleared, destination.start, end)
							if rangeCovered(cleared, view.start, view.end) {
								return false
							}
						}
					}
				case "copy", "append":
					before := flowPoint{point.block, index}
					if call == view.storage.root && builtin.Name() == "append" {
						if effect, known := c.appendEffect(common, flowContext{}); known && effect.backing == appendAllocates {
							for _, remaining := range uncoveredViews(view, cleared) {
								if c.allocatedAppendMayReference(effect, remaining, storage, before, use, values, seen) {
									return true
								}
							}
							return false
						}
					}
					for _, remaining := range uncoveredViews(view, cleared) {
						if source, known := c.writtenReferenceSource(common, remaining); known &&
							c.collectionMayReferenceAt(source, storage, before, use, values, seen) {
							return true
						}
					}
				}
			}
		}
		store, ok := instruction.(*ssa.Store)
		if !ok {
			continue
		}
		destination, ok := c.collectionAddress(store.Addr)
		if !ok || destination.root != view.storage.root || !pathPrefix(destination.path, view.storage.path) {
			continue
		}
		if len(destination.path) > len(view.storage.path) {
			offset := int64(destination.path[len(view.storage.path)])
			if offset >= 0 && (offset < view.start || view.end >= 0 && offset >= view.end || rangeCovered(cleared, offset, offset+1)) {
				continue
			}
		}
		if !slices.Contains(destination.path, -1) {
			key := pathKey(destination.path)
			if written[key] {
				continue
			}
			written[key] = true
		}
		if c.mayReferenceStorage(store.Val, storage, use, values) {
			return true
		}
	}
	for _, predecessor := range point.block.Preds {
		for _, remaining := range uncoveredViews(view, cleared) {
			if c.collectionMayReferenceAt(remaining, storage, flowPoint{predecessor, len(predecessor.Instrs)}, use, values, seen) {
				return true
			}
		}
	}
	return false
}

// The append captures both operands before any later writes to their backing
// arrays. Follow the copied references through the original use point.
func (c *zeroChecker) allocatedAppendMayReference(effect appendEffect, observed collectionView, storage mutationTarget,
	before, use flowPoint, values map[ssa.Value]bool, seen map[collectionVisit]bool) bool {
	offset := int64(0)
	for _, operand := range []collectionView{effect.before, effect.added} {
		part := intersectView(observed, offset, endFromCount(offset, operand.size()))
		if part.size() != 0 {
			operand.start += part.start - offset
			operand.end = endFromCount(operand.start, part.size())
			if c.collectionMayReferenceAt(operand, storage, before, use, values, seen) {
				return true
			}
		}
		offset = effect.before.size()
	}
	return false
}

func (c *zeroChecker) writtenReferenceSource(call *ssa.CallCommon, observed collectionView) (collectionView, bool) {
	var destination, source collectionView
	var known bool
	if call.Value.(*ssa.Builtin).Name() == "append" {
		effect, ok := c.appendEffect(call, flowContext{})
		if !ok && len(call.Args) == 2 {
			// Without an exact transfer, any added reference can land in
			// an overlapping portion of the original backing array.
			destination, known := c.possibleAppendWriteView(call)
			if known && destination.size() != 0 && sameStorage(destination.storage, observed.storage) &&
				rangesOverlap(destination.start, destination.possibleEnd(), observed.start, observed.end) {
				return c.collectionOf(call.Args[1])
			}
			return collectionView{}, false
		}
		destination, source, known = effect.writes, effect.added, ok
	} else if destination, known = c.builtinWriteView(call); known {
		value := call.Args[1]
		source, known = c.collectionOf(value)
		if slice, sliced := value.(*ssa.Slice); !known && sliced {
			// An unknown slice start can select any element in the backing range.
			source, known = c.collectionOf(slice.X)
			source.end, source.dynamicStart = source.capacity.max, true
		}
	}
	if !known || !sameStorage(destination.storage, observed.storage) {
		return collectionView{}, false
	}
	overlap := intersectView(observed, destination.start, destination.possibleEnd())
	if overlap.size() == 0 {
		return collectionView{}, false
	}
	if destination.dynamicStart || source.dynamicStart {
		return source, true
	}
	source.start += overlap.start - destination.start
	source.end = endFromCount(source.start, overlap.size())
	return source, true
}

func (storage mutationTarget) overlaps(target address) bool {
	if target.root != storage.root {
		return borrowedRoot(target.root) && borrowedRoot(storage.root)
	}
	if !storagePathsOverlap(target.path, storage.path) {
		return false
	}
	if storage.elements != nil && len(target.path) > len(storage.path) {
		index := int64(target.path[len(storage.path)])
		return index < 0 || index >= storage.elements.start && (storage.elements.end < 0 || index < storage.elements.end)
	}
	return true
}

func (storage mutationTarget) overlapsTarget(target mutationTarget) bool {
	if !storage.overlaps(target.address) || !target.overlaps(storage.address) {
		return false
	}
	if storage.elements != nil && target.elements != nil && sameStorage(storage.address, target.address) {
		return rangesOverlap(storage.elements.start, storage.elements.end, target.elements.start, target.elements.end)
	}
	return true
}

func (storage mutationTarget) covers(target address) bool {
	if target.root != storage.root || !pathPrefix(target.path, storage.path) || slices.Contains(storage.path, -1) {
		return false
	}
	if storage.elements == nil {
		return true
	}
	if len(target.path) == len(storage.path) {
		return false
	}
	index := int64(target.path[len(storage.path)])
	return index >= storage.elements.start && index < storage.elements.end
}

func borrowedRoot(value ssa.Value) bool {
	switch value := value.(type) {
	case *ssa.Global, *ssa.Parameter, *ssa.FreeVar:
		return true
	case *ssa.UnOp:
		// Incoming slice field snapshots use their load as the backing root.
		_, slice := value.Type().Underlying().(*types.Slice)
		return value.Op == token.MUL && slice
	}
	return false
}

func borrowedScalarMayAlias(location, destination address, context flowContext) bool {
	if location.root == destination.root || len(location.path)+len(destination.path) != 0 {
		return false
	}
	left, first := location.root.(*ssa.Parameter)
	right, second := destination.root.(*ssa.Parameter)
	if !first || !second {
		return false
	}
	pointer, ok := left.Type().Underlying().(*types.Pointer)
	other, alsoPointer := right.Type().Underlying().(*types.Pointer)
	if !ok || !alsoPointer {
		return false
	}
	basic, scalar := pointer.Elem().Underlying().(*types.Basic)
	if !scalar || !types.Identical(basic, other.Elem().Underlying()) {
		return false
	}
	for value, state := range context.facts {
		if comparison, ok := value.(*ssa.BinOp); ok &&
			(comparison.Op == token.NEQ && state == notZero || comparison.Op == token.EQL && state == isZero) &&
			(comparison.X == left && comparison.Y == right || comparison.Y == left && comparison.X == right) {
			return false
		}
	}
	return true
}
