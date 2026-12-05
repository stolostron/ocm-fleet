package domainconstruct

import (
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

type storageWrite struct {
	target address
	value  ssa.Value
}

type slotPublication struct {
	storage      mutationTarget
	point        flowPoint
	global       address
	dynamicStart bool
}

// An indirect write names the global slot holding the view or pointer.
// Its path and range describe writes relative to the shared storage.
type globalIndirectWrite struct {
	slot     address
	path     []int
	elements *elementRange
}

// Index destinations used by backward storage tracing. Copy and append can
// also write a new concrete payload into existing backing storage.
func (c *zeroChecker) indexStores(functions []*ssa.Function, includeBorrowedBuffers bool) {
	c.stores = make(map[ssa.Value][]storageWrite)
	c.publications = make(map[ssa.Value][]slotPublication)
	c.globalIndirectWrites = make(map[*ssa.Function][]globalIndirectWrite)
	for _, function := range functions {
		var collectionWrites []ssa.CallInstruction
		for _, block := range function.Blocks {
			for index, instruction := range block.Instrs {
				for value := range c.publishedValues(instruction) {
					c.resetWork()
					c.indexPublication(value, instruction, flowPoint{block, index})
				}
				if value, ok := instruction.(ssa.Value); ok && localStorageRoot(value) {
					if _, indexed := c.stores[value]; !indexed {
						c.stores[value] = nil
					}
				}
				if call, ok := instruction.(ssa.CallInstruction); ok {
					if builtin, ok := call.Common().Value.(*ssa.Builtin); ok {
						switch builtin.Name() {
						case "copy", "append", "clear":
							collectionWrites = append(collectionWrites, call)
						}
					}
				}
				store, ok := instruction.(*ssa.Store)
				if !ok {
					continue
				}
				c.resetWork()
				target, known := c.collectionAddress(store.Addr)
				if !known {
					if indirect, ok := publishedPointerWrite(store.Addr); ok {
						c.globalIndirectWrites[function] = append(c.globalIndirectWrites[function], indirect)
					}
					continue
				}
				if _, global := target.root.(*ssa.Global); global {
					if slot, ok := globalSliceSlot(target); ok && len(slot.path) < len(target.path) {
						write := globalIndirectWrite{slot: slot, path: target.path[len(slot.path):]}
						c.globalIndirectWrites[function] = append(c.globalIndirectWrites[function], write)
					}
				} else if target.root.Parent() == function && c.indexedStoreRoot(target.root, includeBorrowedBuffers) {
					c.stores[target.root] = append(c.stores[target.root], storageWrite{target, store.Val})
				}
			}
		}
		for _, instruction := range collectionWrites {
			c.resetWork()
			call := instruction.Common()
			operation := call.Value.(*ssa.Builtin).Name()
			if view, known := c.builtinWriteView(call); known {
				c.indexCollectionWrite(function, view, operation)
				continue
			}
			phi := collectionChoice(call.Args[0], instruction.Block())
			if phi == nil {
				continue
			}
			// The index records possible writes. The use site checks which
			// incoming destinations are feasible and which slots are covered.
			for _, incoming := range phi.Edges {
				view, known := c.collectionOf(incoming)
				if !known {
					continue
				}
				switch operation {
				case "copy":
					if source, known := c.collectionOf(call.Args[1]); known {
						view = copyWriteView(view, source)
					}
				case "append":
					if len(call.Args) != 2 {
						continue
					}
					effect, known := c.appendEffectForView(view, call.Args[1], flowContext{})
					if !known {
						continue
					}
					view = effect.writes
				}
				c.indexCollectionWrite(function, view, operation)
			}
		}
	}
}

func (c *zeroChecker) indexCollectionWrite(function *ssa.Function, view collectionView, operation string) {
	if view.size() == 0 {
		return
	}
	written := mutationTarget{view.storage, &elementRange{view.start, view.possibleEnd()}}
	if _, global := view.storage.root.(*ssa.Global); global {
		if slot, ok := globalSliceSlot(view.storage); ok && sameStorage(slot, view.storage) {
			write := globalIndirectWrite{slot: slot, elements: written.elements}
			c.globalIndirectWrites[function] = append(c.globalIndirectWrites[function], write)
		}
	} else if localStorageRoot(view.storage.root) && operation != "clear" {
		if c.collectionWrites == nil {
			c.collectionWrites = make(map[ssa.Value][]mutationTarget)
		}
		c.collectionWrites[view.storage.root] = append(c.collectionWrites[view.storage.root], written)
	}
}

func (c *zeroChecker) indexPublication(value ssa.Value, instruction ssa.Instruction, point flowPoint) {
	value = unboxSlotArgument(value)
	var site slotPublication
	site.point = point
	if store, ok := instruction.(*ssa.Store); ok {
		site.global, _ = directGlobalSlot(store.Addr)
	}
	if _, slice := value.Type().Underlying().(*types.Slice); slice {
		if view, known := c.collectionOf(value); known {
			c.indexViewPublication(site, view)
		} else if phi := collectionChoice(value, point.block); phi != nil {
			for _, incoming := range phi.Edges {
				if view, known := c.collectionOf(incoming); known {
					c.indexViewPublication(site, view)
				}
			}
		}
	} else if converted, ok := value.(*ssa.SliceToArrayPointer); ok {
		if view, known := c.collectionOf(converted); known && !view.dynamicStart {
			c.indexViewPublication(site, view)
		}
	} else if location, known := c.collectionAddress(value); known && localStorageRoot(location.root) {
		site.storage.address = location
		c.publications[location.root] = append(c.publications[location.root], site)
	}
}

func (c *zeroChecker) indexViewPublication(site slotPublication, view collectionView) {
	// An empty slice can expose elements through spare capacity.
	if localStorageRoot(view.storage.root) && view.capacity.max != view.start {
		site.storage = mutationTarget{view.storage, &elementRange{view.start, view.capacity.max}}
		site.dynamicStart = view.dynamicStart
		c.publications[view.storage.root] = append(c.publications[view.storage.root], site)
	}
}

func directGlobalSlot(value ssa.Value) (address, bool) {
	slot, _ := addressOf(value)
	if _, global := slot.root.(*ssa.Global); global {
		return slot, true
	}
	return address{}, false
}

// Find the slice header before the path enters the slice's backing storage.
func globalSliceSlot(location address) (address, bool) {
	for length := range len(location.path) + 1 {
		slot := address{location.root, location.path[:length]}
		if t := storageType(slot); t != nil {
			if _, slice := t.Underlying().(*types.Slice); slice {
				return slot, true
			}
		}
	}
	return address{}, false
}

// Summarize a write through a pointer loaded from a global slot.
func publishedPointerWrite(value ssa.Value) (globalIndirectWrite, bool) {
	switch value := value.(type) {
	case *ssa.UnOp:
		if value.Op == token.MUL {
			if _, pointer := value.Type().Underlying().(*types.Pointer); pointer {
				if slot, ok := directGlobalSlot(value.X); ok {
					return globalIndirectWrite{slot: slot}, true
				}
			}
		}
	case *ssa.FieldAddr:
		if target, ok := publishedPointerWrite(value.X); ok {
			target.path = append(target.path, value.Field)
			return target, true
		}
	case *ssa.IndexAddr:
		if target, ok := publishedPointerWrite(value.X); ok {
			index, fixed := integerValue(value.Index)
			if !fixed {
				index = -1
			}
			target.path = append(target.path, int(index))
			return target, true
		}
	case *ssa.ChangeType:
		return publishedPointerWrite(value.X)
	}
	return globalIndirectWrite{}, false
}

// Slice results and borrowed buffers can hold values written in this function.
// The zero-storage shortcut has its own eligibility rule for initial contents.
func (c *zeroChecker) indexedStoreRoot(value ssa.Value, includeBorrowedBuffers bool) bool {
	if localStorageRoot(value) {
		return true
	}
	shape := value.Type().Underlying()
	if _, parameter := value.(*ssa.Parameter); includeBorrowedBuffers && parameter {
		switch shape := shape.(type) {
		case *types.Slice:
			return true
		case *types.Pointer:
			_, array := shape.Elem().Underlying().(*types.Array)
			return array
		}
	}
	_, slice := shape.(*types.Slice)
	return slice && c.hasFreshStorageSource(value)
}

// A pointer loaded from a parameter or global slot can address borrowed storage.
func (c *zeroChecker) pointerLoadedFromBorrowedSlot(value ssa.Value) bool {
	load, ok := value.(*ssa.UnOp)
	if !ok || load.Op != token.MUL {
		return false
	}
	slot, known := c.collectionAddress(load.X)
	if !known {
		return false
	}
	switch slot.root.(type) {
	case *ssa.Parameter, *ssa.Global:
		return true
	}
	return false
}

func pointerAssertion(value ssa.Value) *ssa.TypeAssert {
	if extract, ok := value.(*ssa.Extract); ok && extract.Index == 0 {
		value = extract.Tuple
	}
	if assertion, ok := value.(*ssa.TypeAssert); ok {
		if _, pointer := assertion.AssertedType.Underlying().(*types.Pointer); pointer {
			return assertion
		}
	}
	return nil
}

// A borrowed slice header can expose elements of an unknown backing allocation.
func (c *zeroChecker) borrowedSliceElement(value ssa.Value) bool {
	switch value := value.(type) {
	case *ssa.FieldAddr:
		return c.borrowedSliceElement(value.X)
	case *ssa.IndexAddr:
		_, slice := collectionOperandShape(value.X.Type()).(*types.Slice)
		return slice && c.borrowedReference(value.X)
	}
	return false
}

func localStorageRoot(value ssa.Value) bool {
	switch value.(type) {
	case *ssa.MakeSlice:
		return true
	case *ssa.Alloc, *ssa.Call, *ssa.Extract:
		_, pointer := value.Type().Underlying().(*types.Pointer)
		return pointer
	}
	return false
}

// Skip tracing when zero is valid and local writes cannot introduce a payload
// with a stricter zero contract. Opaque factories retain their declared contract,
// as in backward tracing. Unknown mutations only widen existing problems; they
// do not reveal new concrete interface payloads.
// Consider every store, copy, and append, including later writes, so cached
// answers need no flow point or branch assumptions.
func (c *zeroChecker) validZeroStorage(location address, t types.Type) bool {
	return c.zeroType(t, "", wholeValue) == nil && c.onlyZeroStores(location, t, make(map[valueVisit]bool))
}

func (c *zeroChecker) onlyZeroStores(location address, t types.Type, seen map[valueVisit]bool) (valid bool) {
	visit := valueVisit{location.root, pathKey(location.path), t}
	if valid, found := c.zeroStorage[visit]; found {
		return valid
	}
	stores, indexed := c.stores[location.root]
	if !indexed || !c.work.take() {
		return false
	}
	if _, _, _, known := c.rootSource(location.root); known {
		return false // A generic factory's initial contents need its source summary.
	}
	if seen[visit] {
		return false
	}
	seen[visit] = true
	defer func() {
		delete(seen, visit)
		if !c.work.exhausted() {
			if c.zeroStorage == nil {
				c.zeroStorage = make(map[valueVisit]bool)
			}
			c.zeroStorage[visit] = valid
		}
	}()
	for _, write := range c.collectionWrites[location.root] {
		if !c.work.take() || write.overlaps(location) {
			return false
		}
	}
	for _, store := range stores {
		if pathPrefix(location.path, store.target.path) {
			path := location.path[len(store.target.path):]
			if !c.zeroStoredValue(store.value, path, t, seen) {
				return false
			}
		} else if storagePathsOverlap(location.path, store.target.path) {
			return false
		}
	}
	return true
}

func (c *zeroChecker) zeroStoredValue(value ssa.Value, path []int, t types.Type, seen map[valueVisit]bool) bool {
	switch value := value.(type) {
	case *ssa.Const:
		return zeroConstant(value)
	case *ssa.Field:
		return c.zeroStoredValue(value.X, append([]int{value.Field}, path...), t, seen)
	case *ssa.UnOp:
		if value.Op == token.MUL {
			if location, known := c.collectionAddress(value.X); known {
				location.path = append(slices.Clone(location.path), path...)
				return c.onlyZeroStores(location, t, seen)
			}
		}
	}
	return false
}

func storagePathsOverlap(first, second []int) bool {
	for index := range min(len(first), len(second)) {
		// A dynamic array or slice index may refer to any element at this level.
		if first[index] >= 0 && second[index] >= 0 && first[index] != second[index] {
			return false
		}
	}
	return true
}
