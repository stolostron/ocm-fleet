package domainconstruct

import (
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

type valueUse uint8

const (
	wholeValue valueUse = iota
	jsonFields
	jsonAddressableFields
	outputStorage
)

// Decoding accepts output storage. An input/output parameter still consumes
// its prior contents. Standard JSON encoders consume the selected fields of
// plain envelopes, while other declared encoders may inspect the whole input.
func (c *zeroChecker) argumentUse(call *ssa.CallCommon, index int) valueUse {
	function := callObject(call)
	use := wholeValue
	for _, boundary := range c.contracts.boundariesFor(function, c.policies) {
		for _, input := range boundary.Encode {
			if callArgumentIndex(call, input) == index {
				// The first matching encoder supplies the use. A later
				// custom encoder can read fields omitted by default JSON.
				// Combine the matching uses before limiting field selection.
				if boundary.DefaultJSONEncode {
					return jsonFields
				}
				return wholeValue
			}
		}
		for _, destination := range boundary.Decode {
			if callArgumentIndex(call, destination) == index {
				use = outputStorage
			}
		}
	}
	return use
}

func (c *zeroChecker) useForType(t types.Type, use valueUse) valueUse {
	if use.json() && c.policies.lookup(t) != nil {
		return wholeValue
	}
	return jsonUseForType(t, use)
}

func jsonUseForType(t types.Type, use valueUse) valueUse {
	if !use.json() {
		return use
	}
	// A custom hook may inspect ignored fields. Pointer hooks matter when
	// the encoder can address the value.
	for _, name := range []string{"MarshalJSON", "MarshalText"} {
		method, _, _ := types.LookupFieldOrMethod(t, use == jsonAddressableFields, nil, name)
		if function, ok := method.(*types.Func); ok {
			signature := function.Type().(*types.Signature)
			if validEncoder(signature, "json") {
				return wholeValue
			}
		}
	}
	switch t.Underlying().(type) {
	case *types.Pointer, *types.Slice:
		return jsonAddressableFields
	case *types.Map:
		return jsonFields
	}
	return use
}

func (use valueUse) json() bool {
	return use == jsonFields || use == jsonAddressableFields
}

func (use valueUse) forField(field structField) valueUse {
	if use.json() && field.indirect {
		return jsonAddressableFields
	}
	return use
}

type decodeDestination struct {
	value ssa.Value // nil when a slot could not be recovered.
	exact bool      // Only a destination established on every path can prove initialization.
}

// Only a declared root decoder establishes valid domain state on nil error.
// A plain envelope's nested hooks can be skipped for missing fields, so the
// envelope cannot provide the same guarantee. Failure can leave partial writes.
func (c *zeroChecker) decoderInitializes(instruction ssa.CallInstruction, location address, t types.Type, before flowPoint, context flowContext) bool {
	call := instruction.Common()
	initialized, conflicting := false, false
	for _, boundary := range c.contracts.boundariesFor(callObject(call), c.policies) {
		if len(boundary.Decode) == 0 || !c.decodingSucceeded(instruction, boundary.ErrorResult, context) {
			continue
		}
		for _, index := range boundary.Decode {
			argument := contractArgument(call, index)
			for _, destination := range c.decodeDestinations(argument, before, boundary.DefaultJSONDecode, make(map[ssa.Value]bool)) {
				target, known := c.collectionAddress(destination.value)
				if !known {
					conflicting = true
					continue
				}
				if !(mutationTarget{address: location}).overlaps(target) {
					continue
				}
				pointer, ok := destination.value.Type().Underlying().(*types.Pointer)
				if !ok || target.root != location.root || !pathPrefix(location.path, target.path) ||
					slices.Contains(target.path, -1) {
					conflicting = true
					continue
				}
				expected := t
				if len(target.path) < len(location.path) {
					// A native parent decoder can establish the declared policy
					// of its required fields.
					if !types.Identical(storageType(location), t) {
						conflicting = true
						continue
					}
					expected = storageType(target)
				}
				if boundary.skipsNativeDecode(destination.value.Type()) ||
					!c.decoderEstablishes(pointer.Elem(), expected, boundary.Codec) {
					conflicting = true
				} else if destination.exact {
					initialized = true
				}
			}
		}
	}
	return initialized && !conflicting
}

func (c *zeroChecker) decoderEstablishes(decoded, expected types.Type, codec string) bool {
	return types.Identical(decoded, expected) &&
		c.policies.lookup(decoded).supports(codec) && supportsNativeDecode(decoded, codec)
}

func (c *zeroChecker) decodingSucceeded(instruction ssa.CallInstruction, errorIndex int, context flowContext) bool {
	call, ok := instruction.(*ssa.Call)
	if !ok || errorIndex < 0 {
		return false
	}
	if call.Call.Signature().Results().Len() == 1 {
		return c.valueTruth(call, context, make(map[ssa.Value]bool)) == isZero
	}
	if references := call.Referrers(); references != nil {
		for _, reference := range *references {
			if extract, ok := reference.(*ssa.Extract); ok && extract.Index == errorIndex && c.valueTruth(extract, context, make(map[ssa.Value]bool)) == isZero {
				return true
			}
		}
	}
	return false
}

func (c *zeroChecker) decoderInvalidation(instruction ssa.CallInstruction, storage mutationTarget, t types.Type, before flowPoint, context flowContext, members *fieldWrites) (zeroReason, *zeroProblem) {
	call := instruction.Common()
	for _, boundary := range c.contracts.boundariesFor(callObject(call), c.policies) {
		if len(boundary.Decode) == 0 {
			continue
		}
		succeeded := c.decodingSucceeded(instruction, boundary.ErrorResult, context)
		for _, index := range boundary.Decode {
			value := contractArgument(call, index)
			if value == nil {
				continue
			}
			if !succeeded {
				if c.mayReferenceStorage(value, storage, before, make(map[ssa.Value]bool)) {
					return reasonUncheckedError, nil
				}
				continue
			}
			unresolved := false
			for _, destination := range c.decodeDestinations(value, before, boundary.DefaultJSONDecode, make(map[ssa.Value]bool)) {
				target, known := c.collectionAddress(destination.value)
				if !known {
					unresolved = true
					continue
				}
				destinationType := destination.value.Type()
				pointer, ok := destinationType.Underlying().(*types.Pointer)
				if !ok {
					continue
				}
				if boundary.DefaultJSONDecode && c.jsonSliceWritesOverlap(destinationType, target, storage, before, context) {
					return reasonInputMayBeZero, nil
				}
				if target.root != storage.root {
					if storage.elements == nil && borrowedScalarMayAlias(storage.address, target, context) &&
						c.decodeInvalidatesValue(destinationType, t, boundary) {
						return reasonInputMayBeZero, nil
					}
					continue
				}
				if !storage.overlaps(target) {
					continue
				}
				depth := len(target.path) - len(storage.path)
				if depth < 0 && boundary.DefaultJSONDecode && pathPrefix(storage.path, target.path) &&
					!hasJSONDecoder(destinationType) && c.jsonMayClearArray(pointer.Elem(), storage.path[len(target.path):]) {
					return reasonInputMayBeZero, nil
				}
				if storage.elements == nil {
					// A raw scalar decode can erase evidence that the
					// enclosing protected struct is nonzero.
					if members != nil && boundary.DefaultJSONDecode && depth > 0 &&
						pathPrefix(target.path, storage.path) && !slices.Contains(target.path, -1) {
						if _, scalar := pointer.Elem().Underlying().(*types.Basic); scalar &&
							c.decodeInvalidatesValue(destinationType, storageType(target), boundary) {
							members.record(mutationTarget{address: target}, true, mutationPosition(instruction, before))
						}
					}
					if depth < 0 && !types.Identical(pointer.Elem(), storageType(target)) ||
						depth == 0 && c.decodeInvalidatesValue(destinationType, t, boundary) {
						return reasonInputMayBeZero, nil
					}
					continue
				}
				if depth == 0 && boundary.DefaultJSONDecode && jsonCanZeroArray(destinationType) {
					return reasonInputMayBeZero, nil
				}
				if depth < 1 {
					continue
				}
				path := target.path[len(storage.path):]
				if problem := c.projectedStorageProblem(t, path[1:], context.use, func(field types.Type, use valueUse) *zeroProblem {
					if c.decodeInvalidatesValue(destinationType, field, boundary) {
						return c.failedResultProblem(field, reasonInputMayBeZero, use, make(map[types.Type]valueUse))
					}
					return nil
				}); problem != nil {
					problem.path = fieldPath(elementLabel(int64(path[0])), problem.path)
					return problem.reason, problem
				}
			}
			if unresolved && c.mayReferenceStorage(value, storage, before, make(map[ssa.Value]bool)) {
				return reasonInputMayBeZero, nil
			}
		}
	}
	return "", nil
}

// Default JSON writes through a slice's existing capacity. Decoding a short
// array into one of those elements can clear slots still visible to an alias.
func (c *zeroChecker) jsonSliceWritesOverlap(destination types.Type, target address, storage mutationTarget, before flowPoint, context flowContext) bool {
	decoded := destination.Underlying().(*types.Pointer).Elem()
	slice, ok := decoded.Underlying().(*types.Slice)
	if !ok || hasJSONDecoder(destination) {
		return false
	}
	origin := c.exactStoredReference(target, before)
	if origin == nil {
		return false
	}
	view, known := c.collectionOfIn(origin, context)
	if !known || view.storage.root != storage.root || !pathPrefix(storage.path, view.storage.path) {
		return false
	}
	view = boundedView(view, context)
	// A dynamic start can still reuse the backing array. The view's earliest
	// possible start and maximum capacity bound the possible writes.
	end := view.capacity.max
	if end >= 0 && end <= view.start {
		return false
	}
	path := storage.path[len(view.storage.path):]
	if len(path) == 0 && storage.elements != nil {
		return rangesOverlap(view.start, end, storage.elements.start, storage.elements.end) && c.jsonMayClearArray(slice.Elem(), nil)
	}
	if !(mutationTarget{view.storage, &elementRange{view.start, end}}).overlaps(storage.address) {
		return false
	}
	if len(path) > 0 {
		path = path[1:] // The first component selects a backing element.
	}
	return c.jsonMayClearArray(slice.Elem(), path)
}

func (c *zeroChecker) jsonMayClearArray(t types.Type, path []int) bool {
	switch t.Underlying().(type) {
	case *types.Array:
		return jsonCanZeroArray(types.NewPointer(t))
	case *types.Struct:
		if hasJSONDecoder(t) {
			return false
		}
		for field := range c.jsonShape.fields(t, true) {
			if !c.work.take() {
				return false
			}
			if !field.indirect && storagePathsOverlap(path, field.indices) &&
				c.interestingType(field.field.Type()) && c.jsonMayClearArray(field.field.Type(), path[min(len(path), len(field.indices)):]) {
				return true
			}
		}
	}
	return false
}

func (c *zeroChecker) decodeInvalidatesValue(destination, expected types.Type, boundary codecBoundary) bool {
	decoded := destination.Underlying().(*types.Pointer).Elem()
	if boundary.DefaultJSONDecode && jsonCanZeroArray(destination) ||
		boundary.skipsNativeDecode(destination) && c.policies.lookup(decoded) != nil {
		return true
	}
	_, scalar := decoded.Underlying().(*types.Basic)
	return (scalar || !types.Identical(decoded, expected)) && !c.decoderEstablishes(decoded, expected, boundary.Codec)
}

// Default JSON decoding zeroes trailing array slots when the input is short,
// bypassing their element decoders.
func jsonCanZeroArray(destination types.Type) bool {
	decoded := destination.Underlying().(*types.Pointer).Elem()
	array, ok := decoded.Underlying().(*types.Array)
	return ok && array.Len() != 0 && !hasJSONDecoder(destination)
}

// Recover decode slots from local boxing and variadic storage. An unknown or
// conditional output can conflict with a definite write but cannot prove one.
func (c *zeroChecker) decodeDestinations(value ssa.Value, point flowPoint, defaultJSON bool, seen map[ssa.Value]bool) []decodeDestination {
	if value == nil || seen[value] || !c.work.take() {
		return []decodeDestination{{}}
	}
	seen[value] = true
	defer delete(seen, value)
	switch value := value.(type) {
	case *ssa.Const:
		if value.IsNil() {
			return nil
		}
	case *ssa.MakeInterface:
		return c.decodeDestinations(value.X, point, defaultJSON, seen)
	case *ssa.ChangeInterface:
		return c.decodeDestinations(value.X, point, defaultJSON, seen)
	case *ssa.ChangeType:
		if interfaceValueType(value.Type()) && interfaceValueType(value.X.Type()) {
			return c.decodeDestinations(value.X, point, defaultJSON, seen)
		}
	case *ssa.Phi:
		var destinations []decodeDestination
		agree := true
		for _, edge := range value.Edges {
			incoming := c.decodeDestinations(edge, point, defaultJSON, seen)
			if len(incoming) != 1 || !incoming[0].exact || incoming[0].value == nil {
				agree = false
			} else if agree && len(destinations) != 0 {
				agree = c.sameDecodeDestination(destinations[0].value, incoming[0].value)
			}
			if c.work.exhausted() {
				return []decodeDestination{{}}
			}
			destinations = append(destinations, incoming...)
		}
		if agree && len(destinations) != 0 {
			return destinations[:1]
		}
		for index := range destinations {
			destinations[index].exact = false
		}
		return destinations
	case *ssa.UnOp:
		if value.Op == token.MUL {
			if location, known := c.collectionAddress(value.X); known {
				if origin := c.exactStoredReference(location, instructionPoint(value)); origin != nil {
					return c.decodeDestinations(origin, point, defaultJSON, seen)
				}
			}
		}
	}
	if pointer, ok := value.Type().Underlying().(*types.Pointer); ok {
		destinations := []decodeDestination{{value: value, exact: true}}
		_, boxed := pointer.Elem().Underlying().(*types.Interface)
		_, pointerSlot := pointer.Elem().Underlying().(*types.Pointer)
		if defaultJSON && (boxed || pointerSlot) {
			if location, known := c.collectionAddress(value); known {
				references := c.storedReferences(location, point, true)
				if !references.complete {
					destinations = append(destinations, decodeDestination{})
				}
				for origin := range references.origins {
					for _, nested := range c.decodeDestinations(origin, point, defaultJSON, seen) {
						// JSON may follow a stored pointer or replace the slot itself,
						// for example when the input is null.
						nested.exact = false
						destinations = append(destinations, nested)
					}
				}
			}
		}
		return destinations
	}
	if defaultJSON {
		if interfaceValueType(value.Type()) {
			return []decodeDestination{{}}
		}
		return nil // A known non-pointer payload does not provide writable storage.
	}
	view, ok := c.collectionOf(value)
	if !ok || view.dynamicStart {
		return []decodeDestination{{}}
	}
	// Stored slots within the backing capacity remain possible destinations
	// when the length is unknown.
	end := minEnd(view.end, view.capacity.max)
	var destinations []decodeDestination
	visited := make(map[int64]bool)
	for _, store := range c.stores[view.storage.root] {
		if !c.work.take() {
			return []decodeDestination{{}}
		}
		if !pathPrefix(store.target.path, view.storage.path) || len(store.target.path) != len(view.storage.path)+1 {
			continue
		}
		index := int64(store.target.path[len(view.storage.path)])
		if index < view.start || end >= 0 && index >= end {
			continue
		}
		if visited[index] {
			continue
		}
		visited[index] = true
		location := address{root: view.storage.root, path: slices.Clone(store.target.path)}
		references := c.storedReferences(location, point, true)
		if !references.complete {
			destinations = append(destinations, decodeDestination{})
		}
		exact := references.exact() != nil && index < view.guaranteedEnd()
		for origin := range references.origins {
			for _, destination := range c.decodeDestinations(origin, point, defaultJSON, seen) {
				destination.exact = destination.exact && exact
				destinations = append(destinations, destination)
			}
		}
	}
	if int64(len(visited)) != view.size() {
		destinations = append(destinations, decodeDestination{})
	}
	return destinations
}

func (c *zeroChecker) sameDecodeDestination(first, second ssa.Value) bool {
	if !types.Identical(first.Type(), second.Type()) {
		return false
	}
	left, leftKnown := c.collectionAddress(first)
	right, rightKnown := c.collectionAddress(second)
	return leftKnown && rightKnown && sameStorage(left, right) && !slices.Contains(left.path, -1)
}
