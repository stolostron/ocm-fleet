package domainconstruct

import (
	"cmp"
	"go/constant"
	"go/token"
	"go/types"
	"iter"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/exp/typeparams"
	"golang.org/x/tools/go/ssa"
)

// A view identifies a range in one backing allocation. Unknown ends are -1.
// When summarized alternatives have different lengths, end is the possible
// end and shortestEnd is the guaranteed end. A symbolic length is relative
// to lengthBase in the backing storage.
type collectionView struct {
	storage      address
	element      types.Type
	start        int64
	end          int64
	shortestEnd  *int64
	capacity     capacityBounds
	length       ssa.Value
	lengthBase   int64
	dynamicStart bool
	offset       ssa.Value // The offset of a single dynamically shifted view.
	value        ssa.Value
}

type incomingSliceField struct {
	parameter *ssa.Parameter
	path      string
}

func (view collectionView) size() int64 {
	if view.end < 0 {
		return -1
	}
	return max(0, view.end-view.start)
}

func (view collectionView) guaranteedSize() int64 {
	if view.shortestEnd == nil {
		return view.size()
	}
	if *view.shortestEnd < 0 {
		return -1
	}
	return max(0, minEnd(view.end, *view.shortestEnd)-view.start)
}

func (view collectionView) guaranteedEnd() int64 {
	return endFromCount(view.start, view.guaranteedSize())
}

func (view collectionView) capacityMatchesLength() bool {
	slice, ok := view.value.(*ssa.Slice)
	return ok && sameLength(slice.High, slice.Max)
}

func (view *collectionView) setLengthBounds(shortest, longest int64) {
	view.end, view.shortestEnd = endFromCount(view.start, longest), nil
	if shortest != longest {
		end := endFromCount(view.start, shortest)
		view.shortestEnd = &end
	}
}

// A dynamically shifted view has a length, but can reach any slot between
// its minimum start and the original backing capacity.
func (view collectionView) possibleEnd() int64 {
	if view.dynamicStart && view.size() != 0 {
		return view.capacity.max
	}
	return view.end
}

// Capacity bounds are exclusive offsets in the backing array. A maximum
// of -1 is unbounded. Reslicing can shorten a view without losing its capacity.
type capacityBounds struct{ min, max int64 }

func exactCapacity(end int64) capacityBounds {
	return capacityBounds{max(0, end), end}
}

type elementRange struct{ start, end int64 }

type collectionVisit struct {
	point   flowPoint
	root    ssa.Value
	path    string
	start   int64
	end     int64
	cleanup int
}

func (c *zeroChecker) checkCollectionBuiltin(instruction ssa.CallInstruction, point flowPoint, context flowContext) bool {
	call := instruction.Common()
	builtin, ok := call.Value.(*ssa.Builtin)
	if !ok {
		return false
	}
	switch name := builtin.Name(); name {
	case "len", "cap":
		if c.ownRepresentation(call.Args[0].Type(), point) {
			return true
		}
		switch call.Args[0].Type().Underlying().(type) {
		case *types.Array, *types.Slice, *types.Map, *types.Chan:
			return true
		}
	case "append", "copy", "clear":
		destination := call.Args[0]
		var view collectionView
		var known bool
		if name != "append" {
			if guardedEmptySlice(destination, context) {
				return true
			}
			if view, known = c.collectionOfIn(destination, context); known {
				view = boundedView(view, context)
				if view.size() == 0 {
					return true
				}
			}
		}
		if c.freshCollection(destination, context, make(map[ssa.Value]bool)) &&
			!c.builtinWritesSharedBacking(call, view, known, point, context) {
			return true
		}
		if name != "append" && c.valueTruth(destination, context, make(map[ssa.Value]bool)) == isZero {
			return true
		}
		if name == "clear" {
			if slice, ok := collectionOperandShape(destination.Type()).(*types.Slice); ok {
				if problem := c.zeroType(slice.Elem(), "", wholeValue); problem != nil {
					problem.reason = reasonCleared
					c.report(zeroUse{pos: instruction.Pos(), call: call}, problem.withQueryCertainty(c.work, destination), "clear", destination)
				}
			}
		} else {
			for index, argument := range call.Args[1:] {
				var problem *zeroProblem
				destination, destKnown := c.collectionOfIn(call.Args[0], context)
				source, sourceKnown := c.collectionOfIn(argument, context)
				if name == "copy" && destKnown && sourceKnown {
					destination, source = boundedView(destination, context), boundedView(source, context)
					writes := copyWriteView(destination, source)
					count := writes.size()
					definite := count >= 0 && writes.guaranteedSize() == count
					source.end = endFromCount(source.start, count)
					problem = c.collectionStorageProblem(source, point, context, make(map[valueVisit]bool), nil, make(map[collectionVisit]bool))
					if !definite {
						problem = problem.uncertain()
					}
				} else {
					problem = c.problem(argument, nil, argument.Type(), point, context, make(map[valueVisit]bool))
				}
				if problem != nil {
					c.report(zeroUse{pos: instruction.Pos(), call: call, argument: index + 1}, problem.withQueryCertainty(c.work, argument), "store-element", argument)
				}
			}
		}
		return true
	}
	return false
}

func (c *zeroChecker) builtinWritesSharedBacking(call *ssa.CallCommon, view collectionView, known bool, point flowPoint, context flowContext) bool {
	switch call.Value.(*ssa.Builtin).Name() {
	case "append":
		slice, ok := collectionOperandShape(call.Args[0].Type()).(*types.Slice)
		if !ok || !c.interestingType(slice.Elem()) {
			return false
		}
		if effect, ok := c.appendEffect(call, context); ok {
			view, known = effect.writes, true
		} else {
			view, known = c.possibleAppendWriteView(call)
		}
	case "copy":
		if known && c.interestingType(view.element) {
			if source, ok := c.collectionOfIn(call.Args[1], context); ok {
				view = copyWriteView(view, boundedView(source, context))
			}
		}
	}
	if !known || view.size() == 0 || !c.interestingType(view.element) {
		return false
	}
	return c.storageSharedBefore(mutationTarget{view.storage, &elementRange{view.start, view.possibleEnd()}}, point)
}

func (c *zeroChecker) freshCollection(value ssa.Value, context flowContext, seen map[ssa.Value]bool) bool {
	if seen[value] {
		return true
	}
	seen[value] = true
	if view, ok := c.collectionOfIn(value, context); ok && c.freshStorageAt(view.storage.root, context) {
		return true
	}
	switch value := value.(type) {
	case *ssa.Const:
		return value.IsNil()
	case *ssa.Phi:
		for _, incoming := range value.Edges {
			if !c.freshCollection(incoming, context, seen) {
				return false
			}
		}
		return true
	case *ssa.Call:
		if builtin, ok := value.Call.Value.(*ssa.Builtin); ok && builtin.Name() == "append" {
			return c.freshCollection(value.Call.Args[0], context, seen)
		}
	}
	return false
}

func (c *zeroChecker) freshStorageAt(root ssa.Value, context flowContext) bool {
	if !c.hasFreshStorageSource(root) {
		return false
	}
	if call, result, ok := resultProducer(root); ok {
		// An inferred source can describe only the successful result.
		return c.resultStatusesChecked(call, result, context)
	}
	return true
}

// A fresh source can be used to index writes even when its success is unchecked.
func (c *zeroChecker) hasFreshStorageSource(root ssa.Value) bool {
	switch root := root.(type) {
	case *ssa.Alloc, *ssa.MakeSlice:
		return true
	case *ssa.Call, *ssa.Extract:
		if call, ok := root.(*ssa.Call); ok {
			if effect, known := c.appendEffect(&call.Call, flowContext{}); known && effect.backing == appendAllocates {
				return true
			}
		}
		source, _, _, known := c.rootSource(root)
		return known && freshSource(source)
	}
	return false
}

func (c *zeroChecker) collectionProblem(value ssa.Value, point flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	if view, ok := c.collectionOfIn(value, context); ok {
		return c.collectionStorageProblem(view, point, context, seen, nil, make(map[collectionVisit]bool))
	}
	if call, ok := value.(*ssa.Call); ok {
		if builtin, ok := call.Call.Value.(*ssa.Builtin); ok && builtin.Name() == "append" {
			if effect, known := c.appendEffect(&call.Call, context); known && effect.backing == appendMayAllocate {
				// An allocating append copies the prefix before any later repairs.
				if problem := c.collectionAtProblem(effect.before, instructionPoint(call), point, context,
					seen, nil, make(map[collectionVisit]bool)); problem != nil {
					return problem.uncertain()
				}
			}
			for index, argument := range call.Call.Args {
				if index == 1 {
					if added, known := c.collectionOfIn(argument, context); known {
						if problem := c.collectionAtProblem(added, instructionPoint(call), point, context,
							seen, nil, make(map[collectionVisit]bool)); problem != nil {
							return problem
						}
						// A later store to the source can also reach the result
						// when both operands are views of the same backing array.
						destination, known := c.collectionOfIn(call.Call.Args[0], context)
						if !known || !sameStorage(added.storage, destination.storage) {
							continue
						}
					}
				}
				if problem := c.problem(argument, nil, argument.Type(), point, context, seen); problem != nil {
					return problem
				}
			}
		}
	}
	if slice, ok := value.(*ssa.Slice); ok {
		if high, known := integerValue(slice.High); known {
			if view, ok := c.collectionOfIn(slice.X, context); ok && !view.dynamicStart {
				if view.capacity.max >= 0 && high > view.capacity.max-view.start {
					return nil // The slice expression cannot complete with this capacity.
				}
				// A dynamic low bound can expose any slot before the explicit
				// high bound, including capacity beyond the original length.
				view.setLengthBounds(0, high)
				view.length = nil
				return c.collectionStorageProblem(view, point, context, seen, nil, make(map[collectionVisit]bool)).uncertain()
			}
		}
		// A dynamic offset cannot hide a known invalid backing allocation.
		return c.problem(slice.X, nil, slice.X.Type(), point, context, seen)
	}
	return nil
}

func (c *zeroChecker) elementProblem(value, index ssa.Value, projection []int, t types.Type, point flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	read := point
	if load, ok := value.(*ssa.UnOp); ok && load.Op == token.MUL {
		if _, array := value.Type().Underlying().(*types.Array); array {
			read = instructionPoint(load)
		}
	}
	return c.elementAtProblem(value, index, projection, t, read, point, context, seen)
}

func (c *zeroChecker) elementAtProblem(value, index ssa.Value, projection []int, t types.Type, point, use flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	visit := valueVisit{value, pathKey(projection), t}
	if !context.possible || seen[visit] || !c.work.take() {
		return nil
	}
	seen[visit] = true
	defer delete(seen, visit)
	if view, ok := c.collectionOfIn(value, context); ok {
		view = boundedView(view, context)
		offset, known := integerValue(index)
		if !known {
			offset, known = guardedInteger(index, context)
		}
		if known {
			view.start += offset
			view.end, view.shortestEnd = view.start+1, nil
			if !view.dynamicStart && (len(projection) != 0 || !types.Identical(t, view.element)) {
				// Inspect the requested field or converted type at this slot.
				// The collection's element type may allow a zero representation.
				location := view.storage
				location.path = append(slices.Clone(location.path), int(view.start))
				location.path = append(location.path, projection...)
				return c.memoryAtProblem(location, t, point, use, context, seen, make(map[memoryVisit]bool))
			}
		}
		if len(projection) != 0 && !view.dynamicStart && view.end >= 0 {
			return c.projectedElementsProblem(view, projection, t, point, use, context, seen)
		}
		_, scalar := t.Underlying().(*types.Basic)
		converted := len(projection) == 0 && scalar && !types.Identical(t, view.element) &&
			types.Identical(t.Underlying(), view.element.Underlying())
		if converted {
			view.element = t
		}
		problem := relativeElementProblem(c.collectionAtProblem(view, point, use, context, seen, nil, make(map[collectionVisit]bool)))
		// Finding a zero anywhere in a view does not prove an unresolved
		// index selects it. Only a sole accessible element settles that read.
		if converted || !known && view.size() != 1 {
			return problem.uncertain()
		}
		return problem
	}
	if phi, ok := value.(*ssa.Phi); ok {
		var alternatives zeroAlternatives
		for position, incoming := range phi.Edges {
			edge := c.edgeContext(context, phi.Block(), position)
			if edge.possible {
				if alternatives.add(c.elementAtProblem(incoming, index, projection, t, point, use, edge, seen)) {
					break
				}
			}
		}
		return alternatives.problem()
	}
	return relativeElementProblem(c.problem(value, nil, value.Type(), use, context, seen))
}

// SSA loads a slice element's field through its address. Use the original
// index and field path before the wildcard address loses the selected slot.
func (c *zeroChecker) indexedFieldProblem(value ssa.Value, addressPath, projection []int, t types.Type,
	point, use flowPoint, context flowContext, values map[valueVisit]bool) (*zeroProblem, bool) {
	fieldCount := 0
	for {
		switch reference := value.(type) {
		case *ssa.FieldAddr:
			fieldCount++
			value = reference.X
		case *ssa.ChangeType:
			value = reference.X
		case *ssa.IndexAddr:
			if _, literal := integerValue(reference.Index); literal || fieldCount == 0 {
				return nil, false
			}
			view, known := c.collectionOfIn(reference.X, context)
			if !known {
				return nil, false
			}
			view = boundedView(view, context)
			if view.dynamicStart {
				return nil, false
			}
			if offset, fixed := guardedInteger(reference.Index, context); fixed {
				if offset < 0 || view.end >= 0 && offset >= view.size() {
					return nil, true // The indexed read cannot complete.
				}
				view.start += offset
				view.end = view.start + 1
			}
			if view.end < 0 {
				return nil, false
			}
			path := append(addressPath[len(addressPath)-fieldCount:], projection...)
			return c.projectedElementsProblem(view, path, t, point, use, context, values), true
		default:
			return nil, false
		}
	}
}

// Query each candidate's selected member with the shared flow budget. A
// sibling's contents cannot supply evidence about the value being read.
func (c *zeroChecker) projectedElementsProblem(view collectionView, projection []int, t types.Type,
	point, use flowPoint, context flowContext, values map[valueVisit]bool) *zeroProblem {
	location := view.storage
	index := len(location.path)
	location.path = append(slices.Clone(location.path), 0)
	location.path = append(location.path, projection...)
	seen := make(map[memoryVisit]bool)
	for slot := view.start; slot < view.end && c.work.take(); slot++ {
		location.path[index] = int(slot)
		if problem := c.memoryAtProblem(location, t, point, use, context, values, seen); problem != nil {
			if view.size() != 1 {
				return problem.uncertain()
			}
			return problem
		}
	}
	return nil
}

// Collection scans report paths from the backing storage. An indexed use
// consumes only the element, so its diagnostic begins within that element.
func relativeElementProblem(problem *zeroProblem) *zeroProblem {
	if problem != nil && strings.HasPrefix(problem.path, "[") {
		if _, remainder, ok := strings.Cut(problem.path, "]"); ok {
			problem.path = strings.TrimPrefix(remainder, ".")
		}
	}
	return problem
}

func (c *zeroChecker) collectionOf(value ssa.Value) (collectionView, bool) {
	return c.collectionOfIn(value, flowContext{})
}

func (c *zeroChecker) collectionOfIn(value ssa.Value, context flowContext) (collectionView, bool) {
	if c.locating[value] || !c.work.take() {
		return collectionView{}, false
	}
	c.locating[value] = true
	defer delete(c.locating, value)
	switch value := value.(type) {
	case *ssa.Const:
		if slice, ok := value.Type().Underlying().(*types.Slice); ok && value.IsNil() {
			return collectionView{storage: address{root: value}, element: slice.Elem(), value: value}, true
		}
	case *ssa.Call:
		if effect, ok := c.appendEffect(&value.Call, context); ok && effect.backing != appendMayAllocate {
			before, added := effect.before, effect.added
			shortest := before.size() + max(0, added.guaranteedSize())
			longest := endFromCount(before.size(), added.size())
			if effect.backing == appendAllocates {
				before = collectionView{storage: address{root: value}, element: before.element, capacity: capacityBounds{shortest, -1}}
			}
			before.setLengthBounds(shortest, longest)
			before.length, before.value = nil, value
			return before, true
		}
		return c.sourceSliceView(value, 0, value, context)
	case *ssa.Extract:
		if call, ok := value.Tuple.(*ssa.Call); ok {
			return c.sourceSliceView(call, value.Index, value, context)
		}
	case *ssa.Alloc:
		if array, ok := value.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array); ok {
			return collectionView{storage: address{root: value}, element: array.Elem(), end: array.Len(), capacity: exactCapacity(array.Len()), value: value}, true
		}
	case *ssa.MakeSlice:
		slice, ok := collectionOperandShape(value.Type()).(*types.Slice)
		if !ok {
			return collectionView{}, false
		}
		length, known := integerValue(value.Len)
		if !known {
			length = -1
		}
		capacity, known := integerValue(value.Cap)
		if !known {
			capacity = -1
		}
		return collectionView{storage: address{root: value}, element: slice.Elem(), end: length, capacity: exactCapacity(capacity), length: value.Len, value: value}, true
	case *ssa.Parameter, *ssa.FreeVar:
		switch t := value.Type().Underlying().(type) {
		case *types.Slice:
			return collectionView{storage: address{root: value}, element: t.Elem(), end: -1, capacity: capacityBounds{max: -1}, value: value}, true
		case *types.Array:
			return collectionView{storage: address{root: value}, element: t.Elem(), end: t.Len(), capacity: exactCapacity(t.Len()), value: value}, true
		case *types.Pointer:
			if array, ok := t.Elem().Underlying().(*types.Array); ok {
				return collectionView{storage: address{root: value}, element: array.Elem(), end: array.Len(), capacity: exactCapacity(array.Len()), value: value}, true
			}
		}
	case *ssa.SliceToArrayPointer:
		pointer, ok := collectionOperandShape(value.Type()).(*types.Pointer)
		if !ok {
			return collectionView{}, false
		}
		array, ok := pointer.Elem().Underlying().(*types.Array)
		if !ok {
			return collectionView{}, false
		}
		if view, ok := c.collectionOfIn(value.X, context); ok {
			// The conversion exposes exactly the prefix that fits in the array.
			// The slice's remaining capacity is inaccessible through the pointer.
			view.end, view.shortestEnd = view.start+array.Len(), nil
			if !view.dynamicStart {
				view.capacity = exactCapacity(view.end)
			}
			view.length, view.value = nil, value
			return view, true
		}
	case *ssa.Slice:
		if view, ok := c.collectionOfIn(value.X, context); ok {
			view = boundedView(view, context)
			view.capacity.min = max(view.capacity.min, view.guaranteedEnd())
			low := int64(0)
			if value.Low != nil {
				var known bool
				low, known = integerValue(value.Low)
				if !known {
					if value.Low == value.High {
						view.end, view.shortestEnd, view.length, view.value = view.start, nil, nil, value
						if view.dynamicStart {
							view.offset = nil
						} else {
							view.offset = value.Low
						}
						view.dynamicStart = true
						if sameLength(value.Max, value.Low) {
							view.capacity = exactCapacity(view.end)
						}
						return view, true
					}
					return collectionView{}, false
				}
			}
			if value.High != nil {
				view.shortestEnd = nil // A successful reslice has its explicit upper bound.
				if high, known := integerValue(value.High); known {
					view.end = view.start + high
					view.length = nil
				} else {
					view.end, view.length = -1, value.High
					view.lengthBase = view.start
				}
			}
			if value.Max != nil {
				if !view.dynamicStart {
					view.capacity.min = 0
					if max, known := integerValue(value.Max); known {
						view.capacity = exactCapacity(view.start + max)
					}
				}
			}
			view.start += low
			view.value = value
			if view.end < 0 && !view.dynamicStart && view.capacity.max >= 0 {
				// A returning reslice cannot extend beyond the backing capacity.
				view.setLengthBounds(0, max(0, view.capacity.max-view.start))
			}
			return view, true
		}
	case *ssa.ChangeType:
		return c.collectionOfIn(value.X, context)
	case *ssa.Field:
		if origin := c.projectedReference(value.X, []int{value.Field}, make(map[valueVisit]bool), nil); origin != nil {
			return c.collectionOfIn(origin, context)
		}
		if slice, ok := collectionOperandShape(value.Type()).(*types.Slice); ok {
			if storage, ok := c.parameterFieldStorage(value); ok {
				return collectionView{storage: storage, element: slice.Elem(), end: -1, capacity: capacityBounds{max: -1}, value: value}, true
			}
		}
	case *ssa.UnOp:
		if value.Op == token.MUL {
			if array, ok := value.Type().Underlying().(*types.Array); ok {
				if storage, ok := addressOf(value.X); ok {
					return collectionView{storage: storage, element: array.Elem(), end: array.Len(), capacity: exactCapacity(array.Len()), value: value}, true
				}
				if view, ok := c.collectionOfIn(value.X, context); ok {
					view.value = value
					return view, true
				}
			}
			if origin := localLoadOrigin(value); origin != nil {
				return c.collectionOfIn(origin, context)
			}
			if location, ok := c.collectionAddress(value.X); ok {
				if origin := c.exactStoredReference(location, instructionPoint(value)); origin != nil {
					return c.collectionOfIn(origin, context)
				}
				if slice, ok := value.Type().Underlying().(*types.Slice); ok {
					if storage, ok := c.loadedParameterField(value, location); ok {
						return collectionView{storage: storage, element: slice.Elem(), end: -1, capacity: capacityBounds{max: -1}, value: value}, true
					}
					if _, global := directGlobalSlot(value.X); global {
						return collectionView{storage: location, element: slice.Elem(), end: -1, capacity: capacityBounds{max: -1}, value: value}, true
					}
				}
			}
		}
	case *ssa.FieldAddr:
		if array, ok := value.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array); ok {
			if storage, ok := addressOf(value); ok {
				return collectionView{storage: storage, element: array.Elem(), end: array.Len(), capacity: exactCapacity(array.Len()), value: value}, true
			}
		}
	}
	return collectionView{}, false
}

// A slice descriptor in an incoming value retains its backing even when
// SSA emits separate field reads for len and copy. Keep the field path so
// writes through one read can be found when the collection is used via another.
func (c *zeroChecker) parameterFieldStorage(value *ssa.Field) (address, bool) {
	if !c.work.take() {
		return address{}, false
	}
	switch base := value.X.(type) {
	case *ssa.Parameter:
		return address{root: base, path: []int{value.Field}}, true
	case *ssa.Field:
		if storage, ok := c.parameterFieldStorage(base); ok {
			storage.path = append(storage.path, value.Field)
			return storage, true
		}
	}
	return address{}, false
}

// Unchanged reads of a pointer parameter's field share the incoming backing.
// Use the loaded slice as the storage root so rewriting the field cannot
// replace the backing of an earlier read. SSA can also keep a by-value
// parameter in a local slot.
func (c *zeroChecker) loadedParameterField(load *ssa.UnOp, location address) (address, bool) {
	if len(location.path) == 0 {
		return address{}, false
	}
	end := instructionPoint(load)
	if parameter, incoming := location.root.(*ssa.Parameter); incoming && parameter.Parent() == load.Parent() {
		start := flowPoint{block: load.Parent().Blocks[0]}
		if c.storageUnchanged(location, start, end, make(map[*ssa.BasicBlock]bool)) && !c.work.exhausted() {
			key := incomingSliceField{parameter, pathKey(location.path)}
			if first := c.incomingSlices[key]; first != nil {
				return address{root: first}, true
			}
			if c.incomingSlices == nil {
				c.incomingSlices = make(map[incomingSliceField]ssa.Value)
			}
			c.incomingSlices[key] = load
			return address{root: load}, true
		}
		return address{}, false
	}
	allocation, local := location.root.(*ssa.Alloc)
	if !local || allocation.Heap || allocation.Referrers() == nil {
		return address{}, false
	}
	for _, reference := range *allocation.Referrers() {
		if !c.work.take() {
			return address{}, false
		}
		store, ok := reference.(*ssa.Store)
		if !ok || store.Addr != allocation {
			continue
		}
		parameter, ok := store.Val.(*ssa.Parameter)
		if !ok || !store.Block().Dominates(end.block) {
			continue
		}
		start := instructionPoint(store)
		start.index++
		if c.storageUnchanged(location, start, end, make(map[*ssa.BasicBlock]bool)) && !c.work.exhausted() {
			return address{root: parameter, path: location.path}, true
		}
	}
	return address{}, false
}

// Collection views need one backing layout. A conversion can be legal for
// multiple array lengths even though a single view cannot describe them.
func collectionOperandShape(t types.Type) types.Type {
	parameter, ok := types.Unalias(t).(*types.TypeParam)
	if !ok {
		return t.Underlying()
	}
	terms, err := typeparams.NormalTerms(parameter)
	if err != nil || len(terms) == 0 {
		return nil
	}
	shape := terms[0].Type().Underlying()
	for _, term := range terms[1:] {
		if !types.Identical(shape, term.Type().Underlying()) {
			return nil
		}
	}
	return shape
}

func (c *zeroChecker) collectionStorageProblem(view collectionView, point flowPoint, context flowContext, values map[valueVisit]bool, covered []elementRange, seen map[collectionVisit]bool) *zeroProblem {
	view = boundedView(view, context)
	problem := c.collectionAtProblem(view, point, point, context, values, covered, seen)
	if problem != nil && !view.dynamicStart {
		if index, rest, ok := splitElementPath(problem.path); ok && int64(index) >= view.start {
			if view.shortestEnd != nil && int64(index) >= view.guaranteedEnd() {
				problem = problem.uncertain()
			}
			problem.path = fieldPath(elementLabel(int64(index)-view.start), rest)
		}
	}
	return problem
}

func (c *zeroChecker) collectionAtProblem(view collectionView, point, use flowPoint, context flowContext, values map[valueVisit]bool, covered []elementRange, seen map[collectionVisit]bool) *zeroProblem {
	view = boundedView(view, context)
	if !context.possible || view.size() == 0 {
		return nil
	}
	if view.dynamicStart {
		view.end, view.length, view.dynamicStart = view.possibleEnd(), nil, false
		view.offset = nil
		return c.collectionAtProblem(view, point, use, context, values, covered, seen).uncertain()
	}
	if rangeCovered(covered, view.start, view.end) {
		return nil
	}
	visit := collectionVisit{point, view.storage.root, pathKey(view.storage.path), view.start, view.end, context.cleanup.first}
	if seen[visit] {
		return nil
	}
	if !c.work.take() {
		return c.collectionBudgetProblem(view, covered, context.use)
	}
	seen[visit] = true
	defer delete(seen, visit)
	checkedHandoff := false
	for index := point.index - 1; index >= 0; index-- {
		if !c.work.take() {
			return c.collectionBudgetProblem(view, covered, context.use)
		}
		instruction := point.block.Instrs[index]
		if allocation, ok := instruction.(ssa.Value); ok && allocation == view.storage.root && !borrowedRoot(allocation) {
			if call, ok := allocation.(*ssa.Call); ok {
				if effect, known := c.appendEffect(&call.Call, context); known && effect.backing == appendAllocates {
					prefix, appended := effect.before, effect.added
					before := flowPoint{point.block, index}
					initial := intersectView(view, 0, prefix.size())
					if problem := c.copiedCollectionProblem(prefix, initial, 0, before, use, context, values, covered, seen); problem != nil {
						return problem
					}
					tail := intersectView(view, prefix.size(), -1)
					return c.copiedCollectionProblem(appended, tail, prefix.size(), before, use, context, values, covered, seen)
				}
			}
			problem := c.unfilledCollection(view, covered, reasonZeroStorage, context.use)
			if problem != nil && view.guaranteedEnd() <= firstMissing(covered, view.start) {
				if source, _, _, known := c.rootSource(allocation); known && source.Kind == sourceChoice {
					problem = problem.uncertain()
				}
			}
			return problem.step("source", allocation.Pos(), "collection contains zero-initialized elements")
		}
		if store, ok := instruction.(*ssa.Store); ok {
			destination, exact := c.collectionAddress(store.Addr)
			if exact && destination.root == view.storage.root {
				if pathPrefix(view.storage.path, destination.path) {
					if sameStorage(view.storage, destination) {
						if source, known := c.collectionOf(store.Val); known {
							read := flowPoint{point.block, index}
							if load, ok := store.Val.(*ssa.UnOp); ok {
								read = instructionPoint(load)
							}
							return c.copiedCollectionProblem(source, view, 0, read, use, context, values, covered, seen).
								step("assignment", store.Pos(), "assign collection backing storage")
						}
					}
					remaining := view.storage.path[len(destination.path):]
					array := types.NewArray(view.element, max(view.end, 0))
					return c.problem(store.Val, remaining, array, use, context, values).
						step("assignment", store.Pos(), "assign collection backing storage")
				}
				if pathPrefix(destination.path, view.storage.path) && len(destination.path) > len(view.storage.path) {
					offset := int64(destination.path[len(view.storage.path)])
					if offset >= 0 && (offset < view.start || view.end >= 0 && offset >= view.end || rangeCovered(covered, offset, offset+1)) {
						continue
					}
					if offset < 0 && rangeCovered(covered, view.start, view.end) {
						return nil
					}
					remaining := destination.path[len(view.storage.path)+1:]
					if len(remaining) == 0 {
						if problem := c.problem(store.Val, nil, view.element, use, context, values); problem != nil {
							if offset < 0 {
								problem = problem.uncertain()
							}
							problem.path = fieldPath(elementLabel(offset), problem.path)
							return problem.step("assignment", store.Pos(), "assign collection element "+elementLabel(offset))
						}
					} else if offset >= 0 {
						storage := address{view.storage.root, append(slices.Clone(view.storage.path), int(offset))}
						if problem := c.memoryAtProblem(storage, view.element, point, use, context, values, make(map[memoryVisit]bool)); problem != nil {
							problem.path = fieldPath(elementLabel(offset), problem.path)
							return problem
						}
					} else if problem := c.projectedStorageProblem(view.element, remaining, context.use, func(field types.Type, useMode valueUse) *zeroProblem {
						fieldContext := context
						fieldContext.use = useMode
						return c.problem(store.Val, nil, field, use, fieldContext, values)
					}); problem != nil {
						problem.path = fieldPath(elementLabel(offset), problem.path)
						return problem.uncertain().step("assignment", store.Pos(), "assign field of a possibly overlapping element")
					}
					if offset < 0 {
						before := flowPoint{point.block, index}
						return c.collectionAtProblem(view, before, use, context, values, covered, seen).
							afterUnknownMutation(store.Pos(), "indexed write", "collection elements")
					}
					covered = coverRange(covered, offset, offset+1)
				}
			} else if merged, ok := store.Addr.(*ssa.Phi); !exact && ok && types.Identical(store.Val.Type(), view.element) {
				if problem := c.mergedElementStoreProblem(merged, store, view, use, context, values, covered); problem != nil {
					return problem
				}
			} else if _, array := store.Val.Type().Underlying().(*types.Array); !exact && array {
				// A whole array store through a converted slice pointer
				// replaces a range, even when it has no single storage path.
				if target, ok := c.collectionOf(store.Addr); ok && sameStorage(target.storage, view.storage) {
					target = boundedView(target, context)
					written := intersectView(view, target.start, target.possibleEnd())
					if !rangeCovered(covered, written.start, written.end) {
						var problem *zeroProblem
						switch source := store.Val.(type) {
						case *ssa.Const:
							if zeroConstant(source) {
								problem = c.unfilledCollection(written, covered, reasonZeroValue, context.use)
							}
						case *ssa.UnOp:
							if contents, known := c.collectionOf(source); known && !target.dynamicStart {
								problem = c.copiedCollectionProblem(contents, written, target.start, instructionPoint(source), use, context, values, covered, seen)
							} else {
								problem = c.problem(source, nil, source.Type(), use, context, values)
							}
						default:
							problem = c.problem(source, nil, source.Type(), use, context, values)
						}
						if problem != nil {
							if target.dynamicStart {
								problem = problem.uncertain()
							}
							return problem.step("assignment", store.Pos(), "assign through a slice-to-array pointer")
						}
						if !target.dynamicStart {
							covered = coverRange(covered, written.start, written.end)
						}
					}
				}
			}
		}
		if rangeCovered(covered, view.start, view.end) {
			return nil
		}
		before := flowPoint{point.block, index}
		if !checkedHandoff && storageHandoff(instruction) {
			// Earlier handoffs have fewer opportunities to share the storage
			// and no additional uncovered elements.
			checkedHandoff = true
			if problem := c.collectionHandoffProblem(view, covered, flowPoint{point.block, index + 1}, context.use); problem != nil {
				return problem.step("mutation", instructionPosition(instruction, before), "shared collection storage may change during synchronization")
			}
		}
		switch instruction.(type) {
		case ssa.CallInstruction, *ssa.RunDefers, *ssa.Panic:
		default:
			continue
		}
		for execution := range c.executedCallsAt(instruction, before, context) {
			call, before, context := execution.call, execution.before, execution.context
			common := call.Common()
			if builtin, ok := common.Value.(*ssa.Builtin); ok {
				if _, asynchronous := call.(*ssa.Go); asynchronous {
					continue
				}
				if problem, common, affected := c.branchCollectionWrite(execution, view, use, values, covered, seen); len(affected) != 0 {
					if problem != nil {
						return problem
					}
					if common.start < common.end {
						covered = coverRange(covered, common.start, common.end)
					}
					prior := c.collectionAtProblem(view, before, use, context, values, covered, seen)
					if prior != nil {
						index, _, known := splitElementPath(prior.path)
						if !known || index < 0 || slices.ContainsFunc(affected, func(span elementRange) bool {
							return int64(index) >= span.start && (span.end < 0 || int64(index) < span.end)
						}) {
							return prior.uncertain()
						}
					}
					return prior
				}
				switch builtin.Name() {
				case "clear":
					if destination, ok := c.collectionOfIn(common.Args[0], context); ok && sameStorage(destination.storage, view.storage) {
						destination = boundedView(destination, context)
						if destination.size() == 0 || !rangesOverlap(destination.start, destination.possibleEnd(), view.start, view.end) {
							continue
						}
						written := intersectView(view, destination.start, destination.possibleEnd())
						if problem := c.unfilledCollection(written, covered, reasonCleared, context.use); problem != nil {
							if written.end < 0 || destination.guaranteedEnd() < written.end || destination.dynamicStart || execution.conditional {
								problem = problem.uncertain()
							}
							return problem.step("source", call.Pos(), "clear sets collection elements to zero")
						}
						if end := destination.guaranteedEnd(); !execution.conditional && !destination.dynamicStart && written.start < end {
							covered = coverRange(covered, written.start, minEnd(written.end, end))
						}
					}
				case "copy":
					if destination, ok := c.collectionOfIn(common.Args[0], context); ok && sameStorage(destination.storage, view.storage) {
						destination = boundedView(destination, context)
						if source, ok := c.collectionOfIn(common.Args[1], context); ok {
							source = boundedView(source, context)
							if destination.dynamicStart {
								continue
							}
							writes := copyWriteView(destination, source)
							transferred := intersectView(view, writes.start, writes.end)
							covers := !execution.conditional && copyCoversView(destination, source, view)
							guaranteedEnd := destination.start
							if !execution.conditional {
								guaranteedEnd = writes.guaranteedEnd()
							}
							definite := covers || transferred.end >= 0 && guaranteedEnd >= transferred.end
							if problem := c.copiedCollectionProblem(source, transferred, destination.start, before, use, context, values, covered, seen); problem != nil {
								if !definite {
									problem = problem.uncertain()
								}
								return problem
							}
							if source.dynamicStart {
								// Only an exact source mapping supplies coverage.
								continue
							}
							if covers {
								return nil
							}
							if end := minEnd(guaranteedEnd, transferred.end); transferred.start < end {
								covered = coverRange(covered, transferred.start, end)
							}
							if !definite && transferred.size() != 0 && (source.shortestEnd != nil || destination.shortestEnd != nil) {
								// A longer alternative can overwrite earlier contents
								// even when it does not establish coverage on all paths.
								return c.collectionAtProblem(view, before, use, context, values, covered, seen).uncertain()
							}
						} else {
							problem, end := c.branchCopyProblem(common.Args[1], destination, view, before, use, context, values, covered, seen)
							if problem != nil {
								return problem
							}
							if !execution.conditional && end > destination.start {
								covered = coverRange(covered, destination.start, end)
							}
						}
					}
				case "append":
					effect, known := c.appendEffect(common, context)
					if !known {
						if problem := c.possibleAppendProblem(execution, view, use, values, covered, seen); problem != nil {
							return problem
						}
						continue
					}
					if sameStorage(effect.writes.storage, view.storage) && effect.writes.size() != 0 {
						destination, source := effect.writes, effect.added
						transferred := intersectView(view, destination.start, destination.end)
						if problem := c.copiedCollectionProblem(source, transferred, destination.start, before, use, context, values, covered, seen); problem != nil {
							if execution.conditional || transferred.end < 0 || destination.guaranteedEnd() < transferred.end {
								problem = problem.uncertain()
							}
							return problem
						}
						end := destination.guaranteedEnd()
						if execution.conditional {
							end = destination.start
						} else if result, ok := view.value.(*ssa.Call); ok && &result.Call == common {
							// Each slot added to this result comes from the
							// source, even when the result can be shorter.
							end = destination.end
						}
						if end = min(end, transferred.end); transferred.start < end {
							covered = coverRange(covered, transferred.start, end)
						}
						if transferred.start < transferred.end && end < transferred.end {
							return c.collectionAtProblem(view, before, use, context, values, covered, seen).uncertain()
						}
					}
				}
			} else {
				for _, remaining := range uncoveredViews(view, covered) {
					storage := mutationTarget{remaining.storage, &elementRange{remaining.start, remaining.end}}
					if reason, problem := c.decoderInvalidation(call, storage, view.element, before, context, nil); reason != "" {
						if problem == nil {
							problem = c.failedResultProblem(view.element, reason, context.use, make(map[types.Type]valueUse))
							if problem != nil {
								problem.path = fieldPath(elementLabel(remaining.start), problem.path)
							}
						}
						if problem != nil {
							detail := " may leave partially decoded collection elements without checked success"
							if reason == reasonInputMayBeZero {
								detail = " decodes into collection storage without establishing its domain contract"
							}
							return problem.step("mutation", mutationPosition(call, before), c.callName(common)+detail)
						}
					}
					if c.collectionMutation(common, remaining, before) != mutationReadOnly {
						if problem := c.collectionZeroWriteProblem(execution, storage, remaining.element); problem != nil {
							return problem
						}
						return c.collectionAtProblem(view, before, use, context, values, covered, seen).
							afterUnknownMutation(mutationPosition(call, before), c.callName(common), "collection elements")
					}
				}
			}
		}
		if rangeCovered(covered, view.start, view.end) {
			return nil
		}
	}
	var alternatives zeroAlternatives
	for index, predecessor := range point.block.Preds {
		if c.work.exhausted() {
			if problem := alternatives.problem(); problem != nil {
				return problem.uncertain()
			}
			return c.collectionBudgetProblem(view, covered, context.use)
		}
		edge := c.edgeContext(context, point.block, index)
		if !edge.possible {
			continue
		}
		fill := c.filledByLoop(view, nil, view.element, predecessor, point.block, use, context.use, values)
		if fill.complete || fill.handoff != nil {
			var problem *zeroProblem
			if fill.handoff != nil {
				problem = c.unfilledCollection(view, covered, reasonInputMayBeZero, context.use).uncertain().
					step("mutation", fill.handoff.Pos(), "shared backing storage may change during a channel handoff")
			}
			if alternatives.add(problem) {
				break
			}
			continue
		}
		if fill.fieldStores && view.end >= 0 && len(view.storage.path) == 0 {
			// Use field histories for a partially initialized row. The first
			// missing field in the allocation may have been filled by the loop.
			problem := c.collectionFieldsProblem(view, point, use, edge, values, covered)
			if problem != nil || !c.work.exhausted() {
				if alternatives.add(problem) {
					break
				}
				continue
			}
		}
		previous := view
		if length, ok := view.length.(ssa.Instruction); ok && point.block.Dominates(predecessor) &&
			length.Block() != nil && point.block.Dominates(length.Block()) {
			previous.length = nil // The observed length belongs to a later iteration.
		}
		if alternatives.add(c.collectionAtProblem(previous, flowPoint{predecessor, len(predecessor.Instrs)}, use, edge, values, slices.Clone(covered), seen)) {
			break
		}
	}
	return alternatives.problem()
}

func (c *zeroChecker) collectionFieldsProblem(view collectionView, point, use flowPoint,
	context flowContext, values map[valueVisit]bool, covered []elementRange) *zeroProblem {
	seen := make(map[memoryVisit]bool)
	location := address{root: view.storage.root, path: []int{0}}
	for _, remaining := range uncoveredViews(view, covered) {
		for slot := remaining.start; slot < remaining.end && c.work.take(); slot++ {
			location.path[0] = int(slot)
			if problem := c.memoryAtProblem(location, view.element, point, use, context, values, seen); problem != nil {
				problem.path = fieldPath(elementLabel(slot), problem.path)
				return problem
			}
		}
	}
	return nil
}

func (c *zeroChecker) collectionZeroWriteProblem(execution executedCall, storage mutationTarget, element types.Type) *zeroProblem {
	call := execution.call.Common()
	fact := c.callContract(call)
	if fact == nil {
		return nil
	}
	for _, effect := range fact.Effects {
		if !c.work.take() {
			return nil
		}
		if effect.Kind != mutationZero {
			continue
		}
		target, known := c.collectionAddress(contractArgument(call, effect.Parameter))
		if !known || len(target.path) != len(storage.path)+1 || !storage.covers(target) ||
			c.callMutation(call, target, execution.before) != mutationZero {
			continue
		}
		problem := c.zeroType(element, "", execution.context.use)
		if problem == nil {
			return nil
		}
		label := elementLabel(int64(target.path[len(storage.path)]))
		problem.path = fieldPath(label, problem.path)
		if _, asynchronous := execution.call.(*ssa.Go); asynchronous || execution.conditional {
			problem = problem.uncertain()
		}
		return problem.step("mutation", mutationPosition(execution.call, execution.before), c.callName(call)+" writes zero to collection element "+label)
	}
	return nil
}

// Recognize writes through merged addresses of individual elements. A possible
// target can introduce an invalid value without establishing definite coverage.
func (c *zeroChecker) mergedElementStoreProblem(merged *ssa.Phi, store *ssa.Store, view collectionView,
	use flowPoint, context flowContext, values map[valueVisit]bool, covered []elementRange) *zeroProblem {
	for _, alternative := range merged.Edges {
		if !c.work.take() {
			return c.collectionBudgetProblem(view, covered, context.use)
		}
		target, known := c.collectionAddress(alternative)
		if !known || target.root != view.storage.root || len(target.path) != len(view.storage.path)+1 ||
			!pathPrefix(target.path, view.storage.path) {
			continue
		}
		offset := int64(target.path[len(view.storage.path)])
		if offset < view.start || view.end >= 0 && offset >= view.end || rangeCovered(covered, offset, offset+1) {
			continue
		}
		problem := c.problem(store.Val, nil, view.element, use, context, values)
		if problem != nil {
			problem.path = fieldPath(elementLabel(offset), problem.path)
			return problem.uncertain().step("assignment", store.Pos(), "assign through a possibly overlapping pointer")
		}
		return nil
	}
	return nil
}

func (c *zeroChecker) collectionBudgetProblem(view collectionView, covered []elementRange, use valueUse) *zeroProblem {
	root := view.storage.root
	switch allocation := root.(type) {
	case *ssa.MakeSlice:
	case *ssa.Alloc:
		// SSA lowers a constant-size make to a backing array allocation.
		if allocation.Comment != "makeslice" {
			return nil
		}
	default:
		return nil
	}
	if len(c.stores[root]) != 0 || len(c.collectionWrites[root]) != 0 || firstMissing(covered, view.start) >= view.guaranteedEnd() {
		return nil
	}
	return c.unfilledCollection(view, covered, reasonZeroStorage, use).uncertain().
		step("source", root.Pos(), "analysis budget exhausted before establishing initialization")
}

func (c *zeroChecker) collectionHandoffProblem(view collectionView, covered []elementRange, after flowPoint, use valueUse) *zeroProblem {
	if _, arrayValue := view.storage.root.Type().Underlying().(*types.Array); arrayValue || !sharedStorage(view.storage.root) {
		return nil
	}
	problem := c.failedResultProblem(view.element, reasonInputMayBeZero, use, make(map[types.Type]valueUse))
	if problem == nil {
		return nil
	}
	for _, remaining := range uncoveredViews(view, covered) {
		storage := mutationTarget{remaining.storage, &elementRange{remaining.start, remaining.end}}
		if c.storageAffectedByHandoff(storage, after) && !c.work.exhausted() {
			problem.path = fieldPath(elementLabel(remaining.start), problem.path)
			return problem
		}
	}
	return nil
}

func uncoveredViews(view collectionView, covered []elementRange) []collectionView {
	var result []collectionView
	for _, span := range covered {
		if span.end <= view.start {
			continue
		}
		if span.start > view.start {
			child := intersectView(view, view.start, span.start)
			if child.end < 0 || child.start < child.end {
				result = append(result, child)
			}
		}
		view.start = max(view.start, span.end)
	}
	if view.end < 0 || view.start < view.end {
		result = append(result, view)
	}
	return result
}

func copyCoversView(destination, source, view collectionView) bool {
	// With the same slice header, a sufficiently long source writes every
	// slot that exists, even when the destination length varies.
	if destination.value == view.value && destination.start <= view.start && view.end >= 0 &&
		view.end <= destination.end && source.guaranteedSize() >= destination.size() {
		return true
	}
	if destination.start != 0 || source.start != 0 || destination.lengthBase != view.lengthBase {
		return false
	}
	length, ok := destination.length.(*ssa.Call)
	if !ok || len(length.Call.Args) != 1 || !sameSliceValue(length.Call.Args[0], source.value) {
		return false
	}
	builtin, ok := length.Call.Value.(*ssa.Builtin)
	return ok && builtin.Name() == "len" && (destination.value == view.value || sameLength(destination.length, view.length))
}

func copyWriteView(destination, source collectionView) collectionView {
	least := max(0, min(destination.guaranteedSize(), source.guaranteedSize()))
	destination.setLengthBounds(least, minEnd(destination.size(), source.size()))
	destination.length = nil
	return destination
}

// A direct branch merge can select different backing storage and lengths. Only
// the prefix written by every feasible source replaces the earlier contents.
func (c *zeroChecker) branchCopyProblem(value ssa.Value, destination, view collectionView, point, use flowPoint, context flowContext,
	values map[valueVisit]bool, covered []elementRange, seen map[collectionVisit]bool) (*zeroProblem, int64) {
	if destination.dynamicStart || destination.end < 0 {
		return nil, destination.start
	}
	end, feasible := destination.end, false
	for source, edge := range c.branchCollectionViews(value, point, context) {
		feasible = true
		if source.dynamicStart || source.end < 0 {
			end = destination.start
			continue
		}
		writes := copyWriteView(destination, source)
		transferred := intersectView(view, writes.start, writes.end)
		if problem := c.copiedCollectionProblem(source, transferred, destination.start, point, use, edge, values, covered, seen); problem != nil {
			return problem.uncertain(), destination.start
		}
		end = min(end, writes.guaranteedEnd())
	}
	if !feasible || c.work.exhausted() {
		return nil, destination.start
	}
	return nil, end
}

func (c *zeroChecker) branchCollectionViews(value ssa.Value, point flowPoint, context flowContext) iter.Seq2[collectionView, flowContext] {
	return func(yield func(collectionView, flowContext) bool) {
		phi := collectionChoice(value, point.block)
		if phi == nil {
			return
		}
		for index, incoming := range phi.Edges {
			if !c.work.take() {
				return
			}
			edge := c.edgeContext(context, phi.Block(), index)
			if !edge.possible {
				continue
			}
			source, known := c.collectionOfIn(incoming, edge)
			if known {
				source = boundedView(source, edge)
			} else {
				source.end = -1
			}
			if !yield(source, edge) {
				return
			}
		}
	}
}

// A two-way merge can be observed on a later dominated path. Loop headers
// require iteration-specific bindings, which this walk leaves unresolved.
func collectionChoice(value ssa.Value, use *ssa.BasicBlock) *ssa.Phi {
	if phi, ok := value.(*ssa.Phi); ok && len(phi.Edges) == 2 && phi.Block().Dominates(use) &&
		!slices.ContainsFunc(phi.Block().Preds, phi.Block().Dominates) {
		return phi
	}
	return nil
}

func (c *zeroChecker) branchCollectionWrite(execution executedCall, observed collectionView, use flowPoint,
	values map[valueVisit]bool, covered []elementRange, seen map[collectionVisit]bool) (*zeroProblem, elementRange, []elementRange) {
	call := execution.call.Common()
	operation := call.Value.(*ssa.Builtin).Name()
	switch operation {
	case "clear":
	case "copy", "append":
		if len(call.Args) != 2 {
			return nil, elementRange{}, nil
		}
	default:
		return nil, elementRange{}, nil
	}
	if _, merged := call.Args[0].(*ssa.Phi); !merged || observed.dynamicStart {
		return nil, elementRange{}, nil
	}
	var affected []elementRange
	var alternatives zeroAlternatives
	// An earlier value is replaced in the fixed range written by every
	// feasible destination. The rest only has a possible overwrite.
	common := elementRange{observed.start, observed.end}
	for destination, edge := range c.branchCollectionViews(call.Args[0], execution.before, execution.context) {
		if !sameStorage(destination.storage, observed.storage) || destination.dynamicStart {
			alternatives.add(nil)
			common = elementRange{}
			continue
		}
		var source collectionView
		known := true
		switch operation {
		case "copy":
			source, known = c.collectionOfIn(call.Args[1], edge)
			if known {
				destination = copyWriteView(destination, boundedView(source, edge))
			}
		case "append":
			effect, ok := c.appendEffectForView(destination, call.Args[1], edge)
			destination, source, known = effect.writes, effect.added, ok
			if !ok {
				alternatives.add(nil)
				common = elementRange{}
				continue
			}
		}
		written := intersectView(observed, destination.start, destination.possibleEnd())
		var problem *zeroProblem
		if written.size() != 0 && !rangeCovered(covered, written.start, written.end) {
			affected = append(affected, elementRange{written.start, written.end})
			if operation == "clear" {
				problem = c.unfilledCollection(written, covered, reasonCleared, edge.use).
					step("source", execution.call.Pos(), "clear sets collection elements to zero")
			} else if known {
				problem = c.copiedCollectionProblem(source, written, destination.start, execution.before, use, edge, values, covered, seen)
			}
			if destination.guaranteedEnd() < written.end || written.end < 0 {
				problem = problem.uncertain()
			}
		}
		alternatives.add(problem)
		if end := destination.guaranteedEnd(); known && end >= 0 {
			common = elementRange{max(common.start, destination.start), minEnd(common.end, end)}
		} else {
			common = elementRange{}
		}
	}
	problem := alternatives.problem()
	if execution.conditional || c.work.exhausted() {
		problem = problem.uncertain()
		common = elementRange{}
	}
	return problem, common, affected
}

// A definite zero write over a fixed array range can replace members of the
// whole value being checked.
func (c *zeroChecker) zeroedMembers(execution executedCall, location address) (mutationTarget, bool) {
	common := execution.call.Common()
	builtin, ok := common.Value.(*ssa.Builtin)
	if _, asynchronous := execution.call.(*ssa.Go); !ok || execution.conditional || asynchronous {
		return mutationTarget{}, false
	}
	var view, source collectionView
	var known bool
	name := builtin.Name()
	switch name {
	case "clear", "copy":
		view, known = c.collectionOfIn(common.Args[0], execution.context)
	case "append":
		effect, resolved := c.appendEffect(common, execution.context)
		view, source, known = effect.writes, effect.added, resolved && effect.backing == appendReuses
	default:
		return mutationTarget{}, false
	}
	if !known || view.storage.root != location.root || !pathPrefix(view.storage.path, location.path) || slices.Contains(view.storage.path, -1) {
		return mutationTarget{}, false
	}
	t := storageType(view.storage)
	if t == nil {
		return mutationTarget{}, false
	}
	if _, array := t.Underlying().(*types.Array); !array {
		return mutationTarget{}, false
	}
	view = boundedView(view, execution.context)
	end := view.guaranteedEnd()
	if view.dynamicStart || end <= view.start {
		return mutationTarget{}, false
	}
	if name != "clear" {
		if _, scalar := view.element.Underlying().(*types.Basic); !scalar {
			return mutationTarget{}, false
		}
		if name == "copy" {
			source, known = c.collectionOfIn(common.Args[1], execution.context)
			source = boundedView(source, execution.context)
			if !known || source.dynamicStart {
				return mutationTarget{}, false
			}
			end = copyWriteView(view, source).guaranteedEnd()
			if end <= view.start {
				return mutationTarget{}, false
			}
		}
		copied := end - view.start
		source.setLengthBounds(copied, copied)
		if c.collectionElementsTruth(source, execution.before, execution.context, make(map[ssa.Value]bool), nil, make(map[collectionVisit]bool)) != isZero {
			return mutationTarget{}, false
		}
	}
	return mutationTarget{view.storage, &elementRange{view.start, end}}, true
}

// Read a copied field in its source slot at the copy. Observe any storage it
// references at use, when the copied or appended value is consumed.
func (c *zeroChecker) collectionWriteProblem(execution executedCall, location address, t types.Type, use flowPoint,
	values map[valueVisit]bool, seen map[memoryVisit]bool) (problem *zeroProblem, definite, overlaps bool) {
	common := execution.call.Common()
	builtin, ok := common.Value.(*ssa.Builtin)
	if !ok {
		return nil, false, false
	}
	switch builtin.Name() {
	case "clear", "copy", "append":
	default:
		return nil, false, false
	}
	if destination, known := c.collectionOfIn(common.Args[0], execution.context); known {
		return c.collectionWriteToView(destination, execution, location, t, use, values, seen)
	}
	var alternatives zeroAlternatives
	definite = true
	for destination, edge := range c.branchCollectionViews(common.Args[0], execution.before, execution.context) {
		branch := execution
		branch.context = edge
		problem, written, possible := c.collectionWriteToView(destination, branch, location, t, use, values, seen)
		alternatives.add(problem)
		definite = definite && written
		overlaps = overlaps || possible
	}
	return alternatives.problem(), definite && overlaps && !c.work.exhausted(), overlaps
}

func (c *zeroChecker) collectionWriteToView(destination collectionView, execution executedCall, location address, t types.Type, use flowPoint,
	values map[valueVisit]bool, seen map[memoryVisit]bool) (problem *zeroProblem, definite, overlaps bool) {
	if destination.storage.root == nil || destination.storage.root != location.root {
		return nil, false, false
	}
	common := execution.call.Common()
	operation := common.Value.(*ssa.Builtin).Name()
	context := execution.context
	var source collectionView
	if operation == "append" {
		if len(common.Args) != 2 {
			return nil, false, false
		}
		effect, known := c.appendEffectForView(destination, common.Args[1], context)
		if !known {
			writes, known := c.possibleAppendWriteView(common)
			if !known || !sameStorage(writes.storage, destination.storage) || writes.size() == 0 {
				return nil, false, false
			}
			added, known := c.collectionOfIn(common.Args[1], context)
			if !known || added.size() != 1 || added.dynamicStart {
				return nil, false, false
			}
			base := len(writes.storage.path)
			if len(location.path) <= base || !pathPrefix(location.path, writes.storage.path) {
				return nil, false, false
			}
			index := int64(location.path[base])
			if index < writes.start || writes.end >= 0 && index >= writes.end {
				return nil, false, false
			}
			writes.start, writes.dynamicStart = index, false
			problem, overlaps := c.copiedFieldProblem(added, writes, location, t, execution, use, values, seen)
			return problem, false, overlaps
		}
		destination, source = effect.writes, effect.added
	}
	base := len(destination.storage.path)
	if len(location.path) <= base || !pathPrefix(location.path, destination.storage.path) {
		return nil, false, false
	}
	destination = boundedView(destination, context)
	index := int64(location.path[base])
	end := minEnd(destination.possibleEnd(), destination.capacity.max)
	if destination.size() == 0 || index < destination.start || end >= 0 && index >= end {
		return nil, false, false
	}
	_, asynchronous := execution.call.(*ssa.Go)
	definite = !execution.conditional && !asynchronous && !destination.dynamicStart && index < destination.guaranteedEnd()
	if operation == "clear" {
		problem := c.zeroType(t, "", context.use)
		if problem != nil {
			problem.reason = reasonCleared
		}
		return problem.step("source", execution.call.Pos(), "clear sets collection elements to zero"), definite, true
	}

	if operation == "copy" {
		var known bool
		source, known = c.collectionOfIn(common.Args[1], context)
		if !known {
			problem, covered, overlaps := c.branchCopyFieldProblem(common.Args[1], destination, location, t, execution, use, values, seen)
			return problem, definite && covered, overlaps
		}
		source = boundedView(source, context)
		definite = definite && index < copyWriteView(destination, source).guaranteedEnd()
	}
	problem, overlaps = c.copiedFieldProblem(source, destination, location, t, execution, use, values, seen)
	return problem, definite && overlaps && !c.work.exhausted(), overlaps
}

func (c *zeroChecker) branchCopyFieldProblem(value ssa.Value, destination collectionView, location address, t types.Type, execution executedCall,
	use flowPoint, values map[valueVisit]bool, seen map[memoryVisit]bool) (problem *zeroProblem, covered, overlaps bool) {
	if destination.dynamicStart || destination.end < 0 {
		return nil, false, false
	}
	covered = true
	for source, edge := range c.branchCollectionViews(value, execution.before, execution.context) {
		if source.dynamicStart || source.end < 0 {
			covered = false
			continue
		}
		branch := execution
		branch.context = edge
		problem, written := c.copiedFieldProblem(source, destination, location, t, branch, use, values, seen)
		if problem != nil {
			return problem, false, true
		}
		index := int64(location.path[len(destination.storage.path)])
		covered = covered && written && index-destination.start < source.guaranteedSize()
		overlaps = overlaps || written
	}
	return nil, covered && overlaps && !c.work.exhausted(), overlaps
}

func (c *zeroChecker) copiedFieldProblem(source, destination collectionView, location address, t types.Type, execution executedCall,
	use flowPoint, values map[valueVisit]bool, seen map[memoryVisit]bool) (*zeroProblem, bool) {
	if destination.dynamicStart || source.dynamicStart {
		// A dynamic offset can still overwrite this field. Extending the
		// check requires finding which source slots can reach it and which
		// writes are guaranteed.
		return nil, false
	}
	base := len(destination.storage.path)
	index := int64(location.path[base])
	offset := source.start + index - destination.start
	end := minEnd(source.end, source.capacity.max)
	if end >= 0 && offset >= end {
		return nil, false
	}
	sourcePath := append(slices.Clone(source.storage.path), int(offset))
	source.storage.path = append(sourcePath, location.path[base+1:]...)
	operation := execution.call.Common().Value.(*ssa.Builtin).Name()
	problem := c.memoryAtProblem(source.storage, t, execution.before, use, execution.context, values, seen).
		step("assignment", execution.call.Pos(), operation+" collection field")
	return problem, true
}

func (c *zeroChecker) copiedCollectionProblem(source, destination collectionView, start int64, point, use flowPoint, context flowContext,
	values map[valueVisit]bool, covered []elementRange, seen map[collectionVisit]bool) *zeroProblem {
	for _, span := range uncoveredViews(destination, covered) {
		mapped := source
		mapped.start += span.start - start
		mapped.end = endFromCount(mapped.start, span.size())
		if problem := c.collectionAtProblem(mapped, point, use, context, values, nil, seen); problem != nil {
			if index, rest, ok := splitElementPath(problem.path); ok {
				destinationIndex := int64(index) - source.start + start
				if source.dynamicStart {
					destinationIndex = -1
					if !span.dynamicStart && span.size() == 1 {
						destinationIndex = span.start
					}
				}
				problem.path = fieldPath(elementLabel(destinationIndex), rest)
			}
			return problem
		}
	}
	return nil
}

type appendBacking uint8

const (
	appendMayAllocate appendBacking = iota
	appendReuses
	appendAllocates
)

type appendEffect struct {
	before, added collectionView
	backing       appendBacking
	writes        collectionView // Guaranteed prefix and possible extent on the original storage.
}

func (c *zeroChecker) appendEffect(call *ssa.CallCommon, context flowContext) (appendEffect, bool) {
	builtin, ok := call.Value.(*ssa.Builtin)
	if !ok || builtin.Name() != "append" || len(call.Args) != 2 {
		return appendEffect{}, false
	}
	before, beforeKnown := c.collectionOfIn(call.Args[0], context)
	if !beforeKnown {
		return appendEffect{}, false
	}
	return c.appendEffectForView(before, call.Args[1], context)
}

func (c *zeroChecker) appendEffectForView(before collectionView, source ssa.Value, context flowContext) (appendEffect, bool) {
	added, addedKnown := c.collectionOfIn(source, context)
	before, added = boundedView(before, context), boundedView(added, context)
	if !addedKnown || before.dynamicStart || added.dynamicStart ||
		before.end < 0 || before.end != before.guaranteedEnd() || before.capacity.max >= 0 && before.end > before.capacity.max {
		return appendEffect{}, false
	}
	if before.capacityMatchesLength() {
		before.capacity = exactCapacity(before.end)
	}
	return appendToBacking(before, added), true
}

// A lower capacity bound can prove reuse. Only an upper bound can prove
// allocation. When either outcome is possible, no old slot must change.
func appendToBacking(before, added collectionView) appendEffect {
	writes := before
	writes.start, writes.length = before.end, nil
	least, most := max(0, added.guaranteedSize()), added.size()
	minSpare := max(0, before.capacity.min-before.end)
	maxSpare := int64(-1)
	if before.capacity.max >= 0 {
		maxSpare = max(0, before.capacity.max-before.end)
	}
	backing := appendMayAllocate
	switch {
	case most >= 0 && most <= minSpare:
		backing = appendReuses
	case maxSpare >= 0 && least > maxSpare:
		backing, least, most = appendAllocates, 0, 0
	default:
		least, most = 0, minEnd(most, maxSpare)
	}
	writes.setLengthBounds(least, most)
	return appendEffect{before: before, added: added, backing: backing, writes: writes}
}

// Even with an unresolved low bound, an append can only write between the
// slice's high bound and its capacity in the original backing storage.
func (c *zeroChecker) unresolvedAppendWriteView(call *ssa.CallCommon) (collectionView, bool) {
	if len(call.Args) != 2 {
		return collectionView{}, false
	}
	slice, ok := call.Args[0].(*ssa.Slice)
	if !ok {
		return collectionView{}, false
	}
	base, known := c.collectionOf(slice.X)
	if !known || base.dynamicStart {
		return collectionView{}, false
	}
	start, exactStart := base.start, false
	if slice.High == nil {
		high := base.guaranteedEnd()
		start = max(start, high)
		exactStart = high >= 0 && high == base.end
	} else if high, fixed := integerValue(slice.High); fixed {
		start += high
		exactStart = true
	}
	end := base.capacity.max
	if limit, fixed := integerValue(slice.Max); fixed {
		end = minEnd(end, base.start+limit)
	}
	if sameLength(slice.High, slice.Max) {
		end = start
	}
	if source, known := c.collectionOf(call.Args[1]); known {
		switch {
		case source.size() == 0 || end >= 0 && source.guaranteedSize() > end-start:
			end = start
		case exactStart && source.size() >= 0:
			end = minEnd(end, start+source.size())
		}
	}
	view := collectionView{storage: base.storage, element: base.element, start: start, capacity: base.capacity, value: slice}
	view.end, view.shortestEnd = end, new(start)
	return view, true
}

// Only the transferred slots can change.
func (c *zeroChecker) builtinWriteView(call *ssa.CallCommon) (collectionView, bool) {
	name := call.Value.(*ssa.Builtin).Name()
	if name == "append" {
		if effect, known := c.appendEffect(call, flowContext{}); known {
			return effect.writes, true
		}
		return c.possibleAppendWriteView(call)
	}
	destination, known := c.collectionOf(call.Args[0])
	if !known {
		return collectionView{}, false
	}
	if name == "copy" {
		if source, known := c.collectionOf(call.Args[1]); known {
			return copyWriteView(destination, source), true
		}
		destination.shortestEnd = new(destination.start)
	}
	return destination, true
}

func (c *zeroChecker) possibleAppendWriteView(call *ssa.CallCommon) (collectionView, bool) {
	destination, known := c.collectionOf(call.Args[0])
	if !known {
		return c.unresolvedAppendWriteView(call)
	}
	if !destination.dynamicStart {
		destination.start = max(destination.start, destination.guaranteedEnd())
	}
	destination.end, destination.shortestEnd = destination.capacity.max, new(destination.start)
	if destination.capacityMatchesLength() {
		destination.end = destination.start
	}
	destination.length = nil
	return destination, true
}

// An unresolved high bound can still leave spare capacity in the observed
// backing array. A zero in the appended values can then reach an uncovered slot.
func (c *zeroChecker) possibleAppendProblem(execution executedCall, view collectionView, use flowPoint,
	values map[valueVisit]bool, covered []elementRange, seen map[collectionVisit]bool) *zeroProblem {
	call := execution.call.Common()
	if len(call.Args) != 2 {
		return nil
	}
	destination, known := c.possibleAppendWriteView(call)
	if !known || !sameStorage(destination.storage, view.storage) || destination.size() == 0 {
		return nil
	}
	affected := intersectView(view, destination.start, destination.possibleEnd())
	if affected.size() == 0 || rangeCovered(covered, affected.start, affected.end) {
		return nil
	}
	source, known := c.collectionOfIn(call.Args[1], execution.context)
	if !known || destination.size() >= 0 && source.guaranteedSize() > destination.size() {
		return nil
	}
	problem := relativeElementProblem(c.collectionAtProblem(source, execution.before, use, execution.context, values, nil, seen))
	if problem == nil {
		return nil
	}
	problem.path = fieldPath(elementLabel(-1), problem.path)
	return problem.uncertain().step("assignment", execution.call.Pos(), "append can overwrite this backing storage")
}

func endFromCount(start, count int64) int64 {
	if count < 0 {
		return -1
	}
	return start + count
}

func boundedView(view collectionView, context flowContext) collectionView {
	if view.offset != nil {
		if offset, known := guardedInteger(view.offset, context); known && offset >= 0 {
			view.start += offset
			if view.end >= 0 {
				view.end += offset
			}
			view.lengthBase += offset
			view.dynamicStart, view.offset = false, nil
		}
	}
	if view.length != nil && (view.end < 0 || view.shortestEnd != nil) {
		if upper, known := guardedInteger(view.length, context); known {
			end := minEnd(view.end, max(view.start, view.lengthBase+upper))
			view.end, view.shortestEnd = end, nil
		}
	}
	return view
}

func guardedEmptySlice(slice ssa.Value, context flowContext) bool {
	length, known := guardedIntegerMatching(context, func(value ssa.Value) bool {
		call, ok := value.(*ssa.Call)
		if !ok {
			return false
		}
		builtin, ok := call.Call.Value.(*ssa.Builtin)
		return ok && builtin.Name() == "len" && call.Call.Args[0] == slice
	})
	return known && length == 0
}

func guardedInteger(target ssa.Value, context flowContext) (int64, bool) {
	return guardedIntegerMatching(context, func(value ssa.Value) bool { return value == target })
}

func guardedIntegerMatching(context flowContext, matches func(ssa.Value) bool) (int64, bool) {
	for value, state := range context.facts {
		comparison, ok := value.(*ssa.BinOp)
		if !ok {
			continue
		}
		equal := comparison.Op == token.EQL && state == notZero || comparison.Op == token.NEQ && state == isZero
		if !equal {
			continue
		}
		for _, pair := range [][2]ssa.Value{{comparison.X, comparison.Y}, {comparison.Y, comparison.X}} {
			if matches(pair[0]) {
				if upper, known := integerValue(pair[1]); known {
					return upper, true
				}
			}
		}
	}
	return 0, false
}

func (c *zeroChecker) unfilledCollection(view collectionView, covered []elementRange, reason zeroReason, use valueUse) *zeroProblem {
	if rangeCovered(covered, view.start, view.end) {
		return nil
	}
	if problem := c.zeroType(view.element, "", use); problem != nil {
		problem.path = fieldPath(elementLabel(firstMissing(covered, view.start)), problem.path)
		problem.reason = reason
		return problem
	}
	return nil
}

func (c *zeroChecker) collectionAddress(value ssa.Value) (address, bool) {
	if change, ok := value.(*ssa.ChangeType); ok {
		return c.collectionAddress(change.X)
	}
	if field, ok := value.(*ssa.FieldAddr); ok {
		if storage, ok := c.collectionAddress(field.X); ok {
			storage.path = append(storage.path, field.Field)
			return storage, true
		}
	}
	if index, ok := value.(*ssa.IndexAddr); ok {
		if view, ok := c.collectionOf(index.X); ok {
			offset := -1
			if fixed, known := integerValue(index.Index); known && !view.dynamicStart {
				offset = int(view.start + fixed)
			}
			return address{root: view.storage.root, path: append(slices.Clone(view.storage.path), offset)}, true
		}
	}
	if load, ok := value.(*ssa.UnOp); ok && load.Op == token.MUL {
		if _, pointer := load.Type().Underlying().(*types.Pointer); pointer {
			return c.loadedPointerAddress(load)
		}
	}
	if assertion := pointerAssertion(value); assertion != nil {
		if concrete := unboxSlotArgument(assertion.X); types.Identical(concrete.Type(), assertion.AssertedType) {
			return c.collectionAddress(concrete)
		}
	}
	return addressOf(value)
}

// A pointer copied from a local field retains the origin at its load.
func (c *zeroChecker) loadedPointerAddress(load *ssa.UnOp) (address, bool) {
	slot, known := addressOf(load.X)
	if _, local := slot.root.(*ssa.Alloc); !known || !local || len(slot.path) == 0 || c.locating[load] {
		return address{}, false
	}
	c.locating[load] = true
	defer delete(c.locating, load)
	if reference := c.exactStoredReference(slot, instructionPoint(load)); reference != nil {
		return c.collectionAddress(reference)
	}
	return address{}, false
}

func sameStorage(first, second address) bool {
	return first.root == second.root && slices.Equal(first.path, second.path)
}

func integerValue(value ssa.Value) (int64, bool) {
	if literal, ok := value.(*ssa.Const); ok && literal.Value != nil && literal.Value.Kind() == constant.Int {
		return constant.Int64Val(literal.Value)
	}
	return 0, false
}

func coverRange(covered []elementRange, start, end int64) []elementRange {
	covered = append(covered, elementRange{start, end})
	slices.SortFunc(covered, func(first, second elementRange) int { return cmp.Compare(first.start, second.start) })
	result := covered[:0]
	for _, span := range covered {
		if len(result) != 0 && result[len(result)-1].end >= span.start {
			result[len(result)-1].end = max(result[len(result)-1].end, span.end)
		} else {
			result = append(result, span)
		}
	}
	return result
}

func firstMissing(covered []elementRange, start int64) int64 {
	for _, span := range covered {
		if span.start > start {
			break
		}
		start = max(start, span.end)
	}
	return start
}

func rangeCovered(covered []elementRange, start, end int64) bool {
	return end >= 0 && firstMissing(covered, start) >= end
}

func minEnd(first, second int64) int64 {
	if first < 0 {
		return second
	}
	if second < 0 {
		return first
	}
	return min(first, second)
}

func rangesOverlap(firstStart, firstEnd, secondStart, secondEnd int64) bool {
	end := minEnd(firstEnd, secondEnd)
	return end < 0 || max(firstStart, secondStart) < end
}

func intersectView(view collectionView, start, end int64) collectionView {
	view.start, view.end = max(view.start, start), minEnd(view.end, end)
	return view
}

func elementLabel(index int64) string {
	if index < 0 {
		return "[index]"
	}
	return "[" + strconv.FormatInt(index, 10) + "]"
}
