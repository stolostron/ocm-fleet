package domainconstruct

import (
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

const maxStoredReferenceOrigins = 8

type referenceSearch struct {
	active              map[memoryVisit]bool
	completed           map[memoryVisit]referenceResult
	cycles              int
	collectAlternatives bool
	observation         *ssa.BasicBlock
	visitOrigin         func(ssa.Value)
}

type referenceResult struct {
	value        ssa.Value
	alternatives []ssa.Value
	complete     bool
}

func (result referenceResult) exact() ssa.Value {
	if result.complete && len(result.alternatives) == 0 {
		return result.value
	}
	return nil
}

func (result referenceResult) origins(yield func(ssa.Value) bool) {
	if result.value == nil || !yield(result.value) {
		return
	}
	for _, value := range result.alternatives {
		if !yield(value) {
			return
		}
	}
}

func (result *referenceResult) addAlternative(value ssa.Value) {
	if value == result.value || slices.Contains(result.alternatives, value) {
		return
	}
	if len(result.alternatives) >= maxStoredReferenceOrigins-1 {
		result.complete = false
		return
	}
	result.alternatives = append(result.alternatives, value)
}

// An exact projected origin requires all feasible fields to agree.
func (c *zeroChecker) projectedReference(value ssa.Value, path []int, seen map[valueVisit]bool, search *referenceSearch) ssa.Value {
	return c.projectedReferences(value, path, seen, search).exact()
}

func (c *zeroChecker) projectedReferences(value ssa.Value, path []int, seen map[valueVisit]bool, search *referenceSearch) referenceResult {
	visit := valueVisit{value, pathKey(path), value.Type()}
	if seen[visit] {
		return referenceResult{}
	}
	seen[visit] = true
	defer delete(seen, visit)
	if len(path) == 0 {
		if search != nil && search.visitOrigin != nil {
			search.visitOrigin(value)
		}
		return referenceResult{value: value, complete: true}
	}
	switch value := value.(type) {
	case *ssa.Const:
		if zeroConstant(value) {
			origin := zeroReference(value.Type(), path)
			return referenceResult{value: origin, complete: origin != nil}
		}
	case *ssa.Field:
		return c.projectedReferences(value.X, append([]int{value.Field}, path...), seen, search)
	case *ssa.Index:
		if index, known := integerValue(value.Index); known {
			return c.projectedReferences(value.X, append([]int{int(index)}, path...), seen, search)
		}
	case *ssa.ChangeType:
		return c.projectedReferences(value.X, path, seen, search)
	case *ssa.Phi:
		if search == nil || !search.collectAlternatives {
			break
		}
		result := referenceResult{complete: true}
		for index, edge := range value.Edges {
			if !c.work.take() {
				result.complete = false
				break
			}
			if !c.referenceEdgeFeasible(search.observation, value.Block(), index) {
				continue
			}
			incoming := c.projectedReferences(edge, path, seen, search)
			result.complete = result.complete && incoming.complete
			for origin := range incoming.origins {
				if result.value == nil {
					result.value = origin
				} else {
					result.addAlternative(origin)
				}
			}
		}
		return result
	case *ssa.UnOp:
		if value.Op == token.MUL {
			if location, ok := c.collectionAddress(value.X); ok {
				location.path = append(slices.Clone(location.path), path...)
				point := instructionPoint(value)
				if search == nil {
					return c.storedReferences(location, point, false)
				}
				return c.referenceOrigin(location, point, search)
			}
		}
	}
	return referenceResult{}
}

// exactStoredReference recovers a local header or pointer without interpreting the
// referenced contents at assignment time. Multiple predecessors must agree;
// unknown effects and loop-carried mutations retain no assumed origin.
func (c *zeroChecker) exactStoredReference(location address, point flowPoint) ssa.Value {
	return c.storedReferences(location, point, false).exact()
}

// Keep concrete candidates for a local slot even when another branch is
// unresolved. An exact origin requires a complete search and agreement.
func (c *zeroChecker) storedReferences(location address, point flowPoint, collectAlternatives bool) referenceResult {
	search := &referenceSearch{
		active:              make(map[memoryVisit]bool),
		collectAlternatives: collectAlternatives && localStorageRoot(location.root),
	}
	return c.referenceOrigin(location, point, search)
}

func (c *zeroChecker) referenceOrigin(location address, point flowPoint, search *referenceSearch) (result referenceResult) {
	if slices.Contains(location.path, -1) {
		return referenceResult{}
	}
	visit := memoryVisit{point: point, root: location.root, path: pathKey(location.path)}
	if result, found := search.completed[visit]; found {
		return result
	}
	if search.active[visit] {
		search.cycles++
		return referenceResult{complete: true} // No header write was found on this cycle.
	}
	if !c.work.take() {
		return referenceResult{}
	}
	search.active[visit] = true
	cycles := search.cycles
	defer func() {
		delete(search.active, visit)
		if search.completed != nil && cycles == search.cycles && !c.work.exhausted() {
			search.completed[visit] = result
		}
	}()
	possiblyChanged := false
	slotType := storageType(location)
	pointerSlot := false
	if slotType != nil {
		_, pointerSlot = slotType.Underlying().(*types.Pointer)
	}
	localSlot := pointerSlot && !borrowedRoot(location.root)
	for index := point.index - 1; index >= 0; index-- {
		if !c.work.take() {
			return referenceResult{}
		}
		instruction := point.block.Instrs[index]
		if value, ok := instruction.(ssa.Value); ok && value == location.root {
			value := zeroStoredReference(location)
			return referenceResult{value: value, complete: value != nil && !possiblyChanged}
		}
		if store, ok := instruction.(*ssa.Store); ok {
			target, known := c.collectionAddress(store.Addr)
			tracked := mutationTarget{address: location}
			if !known && storeTypeMayOverwrite(store.Val.Type(), slotType) &&
				c.storeMayOverlap(store.Addr, tracked, make(map[ssa.Value]bool)) {
				return referenceResult{}
			}
			if known && tracked.overlaps(target) {
				if target.root != location.root {
					return referenceResult{}
				}
				if sameStorage(target, location) {
					if search.visitOrigin != nil {
						search.visitOrigin(store.Val)
					}
					return referenceResult{value: store.Val, complete: !possiblyChanged}
				}
				if pathPrefix(location.path, target.path) {
					path := location.path[len(target.path):]
					origin := c.projectedReferences(store.Val, path, make(map[valueVisit]bool), search)
					origin.complete = origin.complete && origin.value != nil && !possiblyChanged
					return origin
				}
				if storagePathsOverlap(target.path, location.path) {
					return referenceResult{}
				}
			}
		}
		if _, scheduled := instruction.(*ssa.Defer); scheduled {
			continue
		}
		if storageHandoff(instruction) && sharedStorage(location.root) &&
			c.storageAffectedByHandoff(mutationTarget{address: location}, flowPoint{point.block, index + 1}) {
			return referenceResult{}
		}
		if call, ok := instruction.(ssa.CallInstruction); ok {
			common := call.Common()
			if _, launched := instruction.(*ssa.Go); launched && c.callMayMutate(common, location, flowPoint{point.block, index}) {
				return referenceResult{}
			}
			if builtin, ok := common.Value.(*ssa.Builtin); ok {
				switch builtin.Name() {
				case "append", "clear", "copy":
					destination, known := c.builtinWriteView(common)
					if !known || destination.size() == 0 {
						break
					}
					if destination.storage.root != location.root {
						if borrowedRoot(destination.storage.root) && borrowedRoot(location.root) && storeTypeMayOverwrite(destination.element, slotType) {
							return referenceResult{}
						}
						break
					}
					if storagePathsOverlap(destination.storage.path, location.path) {
						if len(location.path) <= len(destination.storage.path) {
							return referenceResult{}
						}
						offset := int64(location.path[len(destination.storage.path)])
						if offset < 0 || offset >= destination.start && (destination.possibleEnd() < 0 || offset < destination.possibleEnd()) {
							return referenceResult{}
						}
					}
				}
				continue
			}
			// A callee can write through a shared global. A selected closure can
			// also reach the slot through a capture.
			if !possiblyChanged {
				before := flowPoint{point.block, index}
				if pointerSlot && common.StaticCallee() == nil {
					possiblyChanged = c.mayReferenceStorage(common.Value, mutationTarget{address: location}, before, make(map[ssa.Value]bool))
				}
				if !possiblyChanged {
					possiblyChanged = c.writesThroughPublication(common, mutationTarget{address: location}, before)
				}
			}
			if closure, ok := common.Value.(*ssa.MakeClosure); ok {
				for _, binding := range closure.Bindings {
					if target, ok := addressOf(binding); ok && target.root == location.root && storagePathsOverlap(target.path, location.path) {
						return referenceResult{}
					}
				}
			}
			for index, argument := range common.Args {
				if pointerSlot {
					argument = unboxSlotArgument(argument)
				}
				if target, ok := addressOf(argument); ok && target.root == location.root {
					// Borrowed slots can also be reached through globals.
					if localSlot && (!storagePathsOverlap(target.path, location.path) ||
						c.callContract(common).effectForParameter(index-callArgumentIndex(common, 0)).Kind == mutationReadOnly) {
						continue
					}
					return referenceResult{}
				}
			}
			possiblyChanged = possiblyChanged || c.sliceArgumentMayWriteSlot(common, location)
		}
	}
	if len(point.block.Preds) > 1 && search.completed == nil {
		search.completed = make(map[memoryVisit]referenceResult)
	}
	result.complete = len(point.block.Preds) != 0 && !possiblyChanged
	for index, predecessor := range point.block.Preds {
		if !c.referenceEdgeFeasible(search.observation, point.block, index) {
			continue
		}
		incoming := c.referenceOrigin(location, flowPoint{predecessor, len(predecessor.Instrs)}, search)
		different := result.value != nil && incoming.value != nil && result.value != incoming.value
		if !search.collectAlternatives && (!incoming.complete || different) {
			return referenceResult{}
		}
		result.complete = result.complete && incoming.complete
		if result.value == nil {
			result.value = incoming.value
		} else if different {
			result.addAlternative(incoming.value)
		}
		for _, value := range incoming.alternatives {
			result.addAlternative(value)
		}
	}
	return result
}

// Replay facts from the observation at a dominating merge. A repeated check
// of the same SSA boolean can exclude a concrete origin on an earlier edge.
func (c *zeroChecker) referenceEdgeFeasible(observation, merge *ssa.BasicBlock, index int) bool {
	if observation == nil || len(merge.Preds) < 2 {
		return true
	}
	context := c.contextAt(observation)
	if !merge.Dominates(observation) {
		// A latch can join branches in an earlier iteration without
		// dominating the use. Replay only facts that survived that iteration.
		var loop *ssa.BasicBlock
		for header := observation.Idom(); header != nil && c.work.take(); header = header.Idom() {
			if header.Dominates(merge) && slices.ContainsFunc(header.Preds, header.Dominates) &&
				c.blockReachedFromPredecessors(merge, header.Preds) == notZero {
				loop = header
				break
			}
		}
		if loop == nil {
			return true
		}
		context = context.clone()
		for value := range context.facts {
			if instruction, ok := value.(ssa.Instruction); ok && instruction.Block() != nil && loop.Dominates(instruction.Block()) {
				delete(context.facts, value)
			}
		}
	}
	return context.possible && (len(context.facts) == 0 || c.edgeContext(context, merge, index).possible)
}

func (c *zeroChecker) slotPublishedBefore(location address, before flowPoint) bool {
	for _, site := range c.publications[location.root] {
		if !c.work.take() {
			return true
		}
		if site.storage.overlaps(location) && c.publicationMayPrecede(site, before) {
			return true
		}
	}
	return false
}

func (c *zeroChecker) publicationMayPrecede(site slotPublication, before flowPoint) bool {
	return site.point.block == before.block && site.point.index < before.index ||
		c.blockReachedFromPredecessors(site.point.block, before.block.Preds) != isZero
}

func unboxSlotArgument(value ssa.Value) ssa.Value {
	for {
		switch box := value.(type) {
		case *ssa.MakeInterface:
			value = box.X
		case *ssa.ChangeInterface:
			value = box.X
		case *ssa.ChangeType:
			if !interfaceValueType(box.Type()) || !interfaceValueType(box.X.Type()) {
				return value
			}
			value = box.X
		default:
			return value
		}
	}
}

func storeTypeMayOverwrite(stored, tracked types.Type) bool {
	switch stored.Underlying().(type) {
	case *types.Struct, *types.Array:
		return true // A whole-value store may overwrite one of its slots.
	}
	return tracked == nil || types.IdenticalIgnoreTags(stored.Underlying(), tracked.Underlying())
}

// An unresolved store may overwrite a reference slot. Only reuse its earlier
// origin when every candidate address is known to be disjoint.
func (c *zeroChecker) storeMayOverlap(value ssa.Value, tracked mutationTarget, active map[ssa.Value]bool) bool {
	if !c.work.take() || active[value] {
		return true
	}
	if target, known := c.collectionAddress(value); known {
		return tracked.overlaps(target)
	}
	active[value] = true
	defer delete(active, value)
	switch value := value.(type) {
	case *ssa.Phi:
		for _, edge := range value.Edges {
			if c.storeMayOverlap(edge, tracked, active) {
				return true
			}
		}
		return false
	case *ssa.FieldAddr:
		return c.storeMayOverlap(value.X, tracked, active)
	case *ssa.IndexAddr:
		return c.storeMayOverlap(value.X, tracked, active)
	case *ssa.ChangeType:
		return c.storeMayOverlap(value.X, tracked, active)
	}
	return true
}

func (c *zeroChecker) sliceArgumentMayWriteSlot(call *ssa.CallCommon, location address) bool {
	if len(location.path) == 0 {
		return false
	}
	for index, argument := range call.Args {
		if _, slice := argument.Type().Underlying().(*types.Slice); !slice {
			continue
		}
		view, known := c.collectionOf(argument)
		if !known || view.storage.root != location.root || len(location.path) <= len(view.storage.path) ||
			!pathPrefix(location.path, view.storage.path) {
			continue
		}
		// The helper can reslice the argument up to its capacity. Check the
		// slot directly to avoid recursion through a full mutation query.
		offset := int64(location.path[len(view.storage.path)])
		if offset >= view.start && (view.capacity.max < 0 || offset < view.capacity.max) &&
			c.callContract(call).effectForParameter(index-callArgumentIndex(call, 0)).Kind != mutationReadOnly {
			return true
		}
	}
	return false
}

func zeroStoredReference(location address) ssa.Value {
	switch location.root.(type) {
	case *ssa.Alloc, *ssa.MakeSlice:
	default:
		return nil
	}
	t := location.root.Type()
	if pointer, ok := t.Underlying().(*types.Pointer); ok {
		t = pointer.Elem()
	}
	return zeroReference(t, location.path)
}

func zeroReference(t types.Type, path []int) ssa.Value {
	for _, index := range path {
		switch structure := t.Underlying().(type) {
		case *types.Struct:
			if index < 0 || index >= structure.NumFields() {
				return nil
			}
			t = structure.Field(index).Type()
		case *types.Array:
			t = structure.Elem()
		case *types.Slice:
			t = structure.Elem()
		default:
			return nil
		}
	}
	switch t.Underlying().(type) {
	case *types.Pointer, *types.Slice, *types.Map, *types.Chan, *types.Interface, *types.Signature:
		return ssa.NewConst(nil, t)
	}
	return nil
}
