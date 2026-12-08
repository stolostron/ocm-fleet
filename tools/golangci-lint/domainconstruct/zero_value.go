package domainconstruct

import (
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ssa"
)

type valueVisit struct {
	value ssa.Value
	path  string
	typ   types.Type
}

type address struct {
	root ssa.Value
	path []int
}

type memoryVisit struct {
	point   flowPoint
	root    ssa.Value
	path    string
	cleanup int
}

type fieldWrites struct {
	targets         []mutationTarget
	possiblyNonzero bool
	latest          token.Pos
}

func (c *zeroChecker) problem(value ssa.Value, path []int, t types.Type, point flowPoint, context flowContext, seen map[valueVisit]bool) (result *zeroProblem) {
	if !context.possible || !c.interestingType(t) || !c.work.take() {
		return nil
	}
	context.use = c.useForType(t, context.use)
	visit := valueVisit{value, pathKey(path), t}
	if seen[visit] {
		return nil
	}
	seen[visit] = true
	defer delete(seen, visit)
	defer func() {
		if result == nil {
			return
		}
		if result.value == "" {
			result = result.withValue(c.valueName(value, path))
		}
		switch value := value.(type) {
		case *ssa.ChangeType, *ssa.Convert:
			result = result.step("conversion", value.Pos(), c.valueReference(value, nil).describe("conversion")+" changes the type without validation")
		case *ssa.Field:
			field := value.X.Type().Underlying().(*types.Struct).Field(value.Field)
			result = result.step("field", value.Pos(), "read field "+field.Name())
		}
	}()
	if _, rawScalar := value.Type().Underlying().(*types.Basic); rawScalar && len(path) == 0 {
		if _, basic := t.Underlying().(*types.Basic); basic {
			switch c.valueTruth(value, context, make(map[ssa.Value]bool)) {
			case notZero:
				return nil
			case isZero:
				return c.zeroType(t, "", context.use).step("source", value.Pos(), "value is zero on this path")
			}
		}
	}

	switch value := value.(type) {
	case *ssa.MakeInterface:
		if context.use == jsonAddressableFields {
			context.use = jsonFields // The concrete value held by an interface is unaddressable.
		}
		return c.problem(value.X, path, value.X.Type(), point, context, seen)
	case *ssa.MakeClosure:
		if function, ok := value.Fn.(*ssa.Function); ok && strings.HasPrefix(function.Synthetic, "bound method wrapper") {
			for _, binding := range value.Bindings {
				if problem := c.problem(binding, nil, binding.Type(), point, context, seen); problem != nil {
					return problem
				}
			}
		}
	case *ssa.TypeAssert:
		return c.assertedProblem(value, value, path, t, point, context, seen)
	case *ssa.Slice:
		if basic, ok := value.Type().Underlying().(*types.Basic); ok && basic.Info()&types.IsString != 0 {
			start, known := stringSliceBound(value.Low, context)
			if known && start == 0 && (value.High == nil || stringLengthOf(value.High, value.X)) {
				return c.problem(value.X, path, t, point, context, seen)
			}
			switch stringSliceTruth(value, start, known, context) {
			case isZero:
				return c.zeroType(t, "", context.use).step("source", value.Pos(), "slice bounds produce an empty string")
			case notZero:
				return nil
			}
			return c.conditionalProblem(t, reasonConversion, context.use).
				step("source", value.Pos(), "slice bounds may produce an empty string")
		}
		return c.collectionProblem(value, point, context, seen)
	case *ssa.MakeSlice:
		return c.collectionProblem(value, point, context, seen)
	case *ssa.SliceToArrayPointer:
		return c.collectionProblem(value, point, context, seen)
	case *ssa.Call:
		if unsafeBuiltin(&value.Call) {
			return nil
		}
		if problem := c.callResultProblem(value, 0, path, t, point, context, seen); problem != nil {
			return problem
		}
		if problem := c.rawValueProblem(value, path, t, point, context.use); problem != nil {
			return problem
		}
		if problem := c.pointerStorageProblem(value, path, t, point, context, seen); problem != nil {
			return problem
		}
		return c.collectionProblem(value, point, context, seen)
	case *ssa.Parameter, *ssa.FreeVar:
		if problem := c.rawValueProblem(value, path, t, point, context.use); problem != nil {
			return problem
		}
		return c.pointerStorageProblem(value, path, t, point, context, seen)
	case *ssa.Index:
		return c.elementProblem(value.X, value.Index, path, t, point, context, seen)
	case *ssa.Const:
		if zeroConstant(value) {
			return c.zeroType(t, "", context.use)
		}
		return nil
	case *ssa.Phi:
		var alternatives zeroAlternatives
		for index, incoming := range value.Edges {
			edge := c.edgeContext(context, value.Block(), index)
			if !edge.possible {
				continue
			}
			if alternatives.add(c.problem(incoming, path, t, point, edge, seen)) {
				break
			}
		}
		return alternatives.problem().step("branch", value.Pos(), "merge values from incoming branches")
	case *ssa.ChangeType:
		if unsafePointerConversion(value.X.Type(), value.Type()) {
			return nil
		}
		return c.problem(value.X, path, t, point, context, seen)
	case *ssa.Convert:
		if unsafePointerConversion(value.X.Type(), value.Type()) {
			return nil
		}
		if target, ok := exactOperandType(value.Type()).Underlying().(*types.Basic); ok && target.Kind() == types.String {
			// A conversion from an integer always produces one rune.
			if source, ok := exactOperandType(value.X.Type()).Underlying().(*types.Basic); ok && source.Info()&types.IsInteger != 0 {
				return nil
			}
		}
		return c.conditionalProblem(t, reasonConversion, context.use)
	case *ssa.ChangeInterface:
		return c.problem(value.X, path, value.X.Type(), point, context, seen)
	case *ssa.Field:
		return c.problem(value.X, append([]int{value.Field}, path...), t, point, context, seen)
	case *ssa.UnOp:
		if value.Op == token.MUL {
			if index, ok := value.X.(*ssa.IndexAddr); ok {
				return c.elementAtProblem(index.X, index.Index, path, t, instructionPoint(value), point, context, seen)
			}
			if location, ok := c.collectionAddress(value.X); ok {
				read := instructionPoint(value)
				if slices.Contains(location.path, -1) {
					if problem, handled := c.indexedFieldProblem(value.X, location.path, path, t, read, point, context, seen); handled {
						return problem
					}
				}
				location.path = append(location.path, path...)
				return c.memoryAtProblem(location, t, read, point, context, seen, make(map[memoryVisit]bool))
			}
			if merge, ok := value.X.(*ssa.Phi); ok {
				return c.mergedPointerRead(merge, nil, path, t, instructionPoint(value), point, context, seen)
			}
			if _, array := value.Type().Underlying().(*types.Array); array {
				if view, ok := c.collectionOf(value); ok {
					// The array load copies the elements at this instruction.
					return c.collectionAtProblem(view, instructionPoint(value), point, context, seen, nil, make(map[collectionVisit]bool))
				}
			}
		}
		if value.Op == token.ARROW {
			return c.conditionalProblem(t, reasonUncheckedReceive, context.use)
		}
		if value.Op == token.SUB {
			return c.problem(value.X, path, t, point, context, seen)
		}
	case *ssa.Alloc, *ssa.FieldAddr, *ssa.IndexAddr:
		if index, ok := value.(*ssa.IndexAddr); ok {
			if pointer, ok := t.Underlying().(*types.Pointer); ok {
				return c.elementProblem(index.X, index.Index, path, pointer.Elem(), point, context, seen)
			}
		}
		if location, ok := c.collectionAddress(value); ok {
			if pointer, ok := t.Underlying().(*types.Pointer); ok {
				location.path = append(location.path, path...)
				return c.memoryProblem(location, pointer.Elem(), point, context, seen, make(map[memoryVisit]bool))
			}
		}
	case *ssa.Extract:
		if result := c.tupleProblem(value, t, context); result != nil {
			return result
		}
		switch tuple := value.Tuple.(type) {
		case *ssa.TypeAssert:
			if value.Index == 0 {
				return c.assertedProblem(value, tuple, path, t, point, context, seen)
			}
		case *ssa.Lookup:
			if value.Index == 0 {
				return c.rawValueProblem(value, path, t, point, context.use)
			}
		case *ssa.UnOp:
			if tuple.Op == token.ARROW && value.Index == 0 {
				return c.rawValueProblem(value, path, t, point, context.use)
			}
		case *ssa.Select:
			if value.Index >= 2 {
				return c.rawValueProblem(value, path, t, point, context.use)
			}
		case *ssa.Next:
			if value.Index != 0 {
				return c.rawValueProblem(value, path, t, point, context.use)
			}
		case *ssa.Call:
			if problem := c.callResultProblem(tuple, value.Index, path, t, point, context, seen); problem != nil {
				return problem
			}
			if problem := c.rawValueProblem(value, path, t, point, context.use); problem != nil {
				return problem
			}
			return c.pointerStorageProblem(value, path, t, point, context, seen)
		}
	case *ssa.Lookup:
		return c.conditionalProblem(t, reasonUncheckedLookup, context.use)
	}
	return nil
}

// Read each directly resolved pointee at the load, after possible later writes.
func (c *zeroChecker) mergedPointerRead(merge, downstream *ssa.Phi, path []int, t types.Type, read, use flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	visit := valueVisit{merge, pathKey(path), t}
	if seen[visit] {
		return nil
	}
	seen[visit] = true
	defer delete(seen, visit)

	// Each pointee history accounts for direct calls through mutation
	// reachability. A store through the merge would require tracking which
	// target the store selected.
	for _, reference := range *merge.Referrers() {
		if !c.work.take() {
			return nil
		}
		switch reference := reference.(type) {
		case *ssa.DebugRef, *ssa.Call:
			continue
		case *ssa.Phi:
			// The downstream merge has already been checked for writes.
			if reference == downstream || reference == merge {
				continue
			}
		case *ssa.UnOp:
			if reference.Op == token.MUL {
				continue
			}
		}
		return nil
	}
	var alternatives zeroAlternatives
	for index, incoming := range merge.Edges {
		if !c.work.take() {
			return alternatives.problem().uncertain()
		}
		if incoming == merge {
			continue
		}
		if constant, ok := incoming.(*ssa.Const); ok && constant.IsNil() {
			continue // A nil dereference cannot return a value.
		}
		edge := c.edgeContext(context, merge.Block(), index)
		if !edge.possible {
			continue
		}
		var problem *zeroProblem
		if location, known := c.collectionAddress(incoming); known {
			location.path = append(location.path, path...)
			problem = c.memoryAtProblem(location, t, read, use, edge, seen, make(map[memoryVisit]bool))
		} else if previous, ok := incoming.(*ssa.Phi); ok {
			problem = c.mergedPointerRead(previous, merge, path, t, read, use, edge, seen)
		}
		if alternatives.add(problem) {
			break
		}
	}
	return alternatives.problem().step("branch", merge.Pos(), "merge pointers from incoming branches")
}

func (c *zeroChecker) assertedProblem(result ssa.Value, assertion *ssa.TypeAssert, path []int, t types.Type, point flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	boxed := assertion.X
	for {
		change, ok := boxed.(*ssa.ChangeInterface)
		if !ok || !c.work.take() {
			break
		}
		boxed = change.X
	}
	if concrete, ok := boxed.(*ssa.MakeInterface); ok {
		if types.Identical(concrete.X.Type(), assertion.AssertedType) {
			return c.problem(concrete.X, path, t, point, context, seen)
		}
		// A generic body can compare types whose identity depends on the
		// instantiation.
		if assertion.Parent().TypeParams().Len() == 0 {
			if asserted, ok := assertion.AssertedType.Underlying().(*types.Interface); ok && types.Implements(concrete.X.Type(), asserted) {
				return c.problem(concrete.X, path, concrete.X.Type(), point, context, seen)
			}
			if assertion.CommaOk {
				return c.zeroType(t, "", context.use)
			}
			return nil // A failed single-result assertion has no value.
		}
	}
	if problem := c.rawValueProblem(result, path, t, point, context.use); problem != nil {
		return problem
	}
	return c.problem(assertion.X, path, t, point, context, seen)
}

// A pointer's construction contract describes its initial contents. Later
// decoding can invalidate those contents even when the pointer is unchanged.
func (c *zeroChecker) pointerStorageProblem(value ssa.Value, path []int, t types.Type, point flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	pointer, ok := t.Underlying().(*types.Pointer)
	if !ok || len(path) != 0 {
		return nil
	}
	if location, ok := c.collectionAddress(value); ok {
		return c.memoryProblem(location, pointer.Elem(), point, context, seen, make(map[memoryVisit]bool))
	}
	return nil
}

// Domain-typed inputs carry a validity contract. Raw data only acquires that
// contract through construction, even when a conversion gives it a domain name.
func (c *zeroChecker) rawValueProblem(value ssa.Value, path []int, target types.Type, point flowPoint, use valueUse) *zeroProblem {
	source := projectedType(value.Type(), path)
	if source == nil {
		return nil
	}
	if _, boxed := source.Underlying().(*types.Interface); boxed {
		return nil // A successful assertion preserves the asserted type's contract.
	}
	if types.Identical(source, target) {
		return nil
	}
	// A collection read can describe a prefix of a whole-array copy with a
	// synthetic shorter array type. Its elements retain their domain contract;
	// this does not authorize a conversion into a protected array type.
	if targetArray, ok := target.(*types.Array); ok && c.policies.lookup(source) == nil {
		if sourceArray, ok := source.Underlying().(*types.Array); ok &&
			targetArray.Len() <= sourceArray.Len() && types.Identical(sourceArray.Elem(), targetArray.Elem()) {
			return nil
		}
	}
	reference := c.valueReference(value, path)
	reason := reasonInputMayBeZero
	entry := "enters this function"
	asserted := false
	switch value := value.(type) {
	case *ssa.Parameter:
		if value.Parent().Signature.Recv() != nil && value.Parent().Params[0] == value {
			entry = "enters this method"
		}
	case *ssa.Call:
		entry = "is returned"
	case *ssa.Extract:
		switch value.Tuple.(type) {
		case *ssa.TypeAssert:
			asserted, entry = true, "is asserted"
		case *ssa.Next:
			entry = "is yielded"
		default:
			entry = "is returned"
		}
	case *ssa.TypeAssert:
		asserted, entry = true, "is asserted"
	case *ssa.FreeVar:
		entry = "is captured"
	}
	detail := reference.describe("value") + " " + entry + " as a plain " + typeName(source)
	if p := c.policies.lookup(source); p != nil {
		if !p.fact.ZeroValid {
			return nil
		}
		reason = reasonSourcePermitsZero
		detail = typeName(source) + " permits zero; conversion does not establish a nonzero " + typeName(target)
	}
	// A type assertion establishes the payload's type, which can still be raw
	// input even at a constructor's return.
	if p := c.policies.lookup(target); p != nil && !asserted {
		if function, ok := point.block.Parent().Object().(*types.Func); ok && p.functions[function.Origin()] {
			return nil // Validation and compatibility are this constructor's contract.
		}
	}
	return c.conditionalProblem(target, reason, use).withValue(reference.expression).step("source", value.Pos(), detail)
}

func projectedType(source types.Type, path []int) types.Type {
	for _, index := range path {
		field := projectedField(source, index)
		if field == nil {
			return nil
		}
		source = field.Type()
	}
	return source
}

func projectedField(source types.Type, index int) *types.Var {
	if pointer, ok := source.Underlying().(*types.Pointer); ok {
		source = pointer.Elem()
	}
	if structure, ok := source.Underlying().(*types.Struct); ok && index >= 0 && index < structure.NumFields() {
		return structure.Field(index)
	}
	return nil
}

func stringSliceTruth(value *ssa.Slice, start int64, startKnown bool, context flowContext) truth {
	if value.High != nil && value.Low == value.High || value.High == nil && stringLengthOf(value.Low, value.X) {
		return isZero
	}
	if value.High == nil {
		return unknown
	}
	if end, endKnown := stringSliceBound(value.High, context); startKnown && endKnown {
		if start == end {
			return isZero
		}
		return notZero
	}
	for condition, state := range context.facts {
		comparison, ok := condition.(*ssa.BinOp)
		if !ok || state == unknown || ((!matchesStringBound(comparison.X, value.Low) || !matchesStringBound(comparison.Y, value.High)) && (!matchesStringBound(comparison.Y, value.Low) || !matchesStringBound(comparison.X, value.High))) {
			continue
		}
		switch comparison.Op {
		case token.EQL:
			return opposite(state)
		case token.NEQ:
			return state
		case token.LSS, token.GTR:
			if state == notZero {
				return notZero
			}
		case token.LEQ, token.GEQ:
			if state == isZero {
				return notZero
			}
		}
	}
	return unknown
}

func stringSliceBound(value ssa.Value, context flowContext) (int64, bool) {
	if value == nil {
		return 0, true // An omitted lower bound is zero.
	}
	if bound, known := integerValue(value); known {
		return bound, true
	}
	return guardedInteger(value, context)
}

func matchesStringBound(candidate, bound ssa.Value) bool {
	if candidate == bound {
		return true
	}
	actual, known := integerValue(candidate)
	if bound == nil {
		return known && actual == 0
	}
	expected, fixed := integerValue(bound)
	return known && fixed && actual == expected
}

func stringLengthOf(length, value ssa.Value) bool {
	if call, ok := length.(*ssa.Call); ok {
		builtin, ok := call.Call.Value.(*ssa.Builtin)
		return ok && builtin.Name() == "len" && call.Call.Args[0] == value
	}
	return false
}

func (c *zeroChecker) tupleProblem(value *ssa.Extract, t types.Type, context flowContext) *zeroProblem {
	guardIndex, success, reason := -1, unknown, zeroReason("")
	switch tuple := value.Tuple.(type) {
	case *ssa.Call:
		results := tuple.Type().(*types.Tuple)
		for index := range results.Len() {
			if index == value.Index || !c.errorStatus(results.At(index).Type()) || c.tupleGuardChecked(tuple, index, isZero, context) {
				continue
			}
			if fact := c.callContract(&tuple.Call); fact != nil && slices.Contains(fact.ZeroOnError, value.Index) &&
				c.tupleGuardChecked(tuple, index, notZero, context) {
				return c.zeroType(t, "", context.use)
			}
			return c.uncheckedCallResult(tuple, value.Index, t, reasonUncheckedError, context.use)
		}
	case *ssa.Lookup:
		if value.Index == 0 {
			guardIndex, success, reason = 1, notZero, reasonUncheckedLookup
		}
	case *ssa.UnOp:
		if tuple.Op == token.ARROW && value.Index == 0 {
			guardIndex, success, reason = 1, notZero, reasonUncheckedReceive
		}
	case *ssa.TypeAssert:
		if value.Index == 0 {
			guardIndex, success, reason = 1, notZero, reasonUncheckedAssert
		}
	case *ssa.Select:
		if value.Index >= 2 {
			guardIndex, success, reason = 1, notZero, reasonUncheckedReceive
		}
	}
	if call, ok := value.Tuple.(*ssa.Call); ok {
		if value.Index == 0 && c.contracts.hasPresence(callObject(&call.Call)) &&
			!c.tupleGuardChecked(value.Tuple, 1, notZero, context) {
			if optionalGet(callObject(&call.Call)) {
				// Unlike an arbitrary presence API's inactive payload, Get
				// returns exactly zero T on absence. Nil pointers and empty
				// collections therefore retain their ordinary valid zeros.
				return c.conditionalProblem(t, reasonUncheckedPresence, context.use)
			}
			return c.uncheckedCallResult(call, value.Index, t, reasonUncheckedPresence, context.use)
		}
		return nil
	}
	if guardIndex < 0 || c.tupleGuardChecked(value.Tuple, guardIndex, success, context) {
		return nil
	}
	return c.conditionalProblem(t, reason, context.use)
}

func (c *zeroChecker) tupleGuardChecked(tuple ssa.Value, index int, success truth, context flowContext) bool {
	if references := tuple.Referrers(); references != nil {
		for _, reference := range *references {
			if guard, ok := reference.(*ssa.Extract); ok && guard.Index == index {
				if c.valueTruth(guard, context, make(map[ssa.Value]bool)) == success {
					return true
				}
				if success == isZero && isErrorType(guard.Type()) && c.errorGuardChecked(guard, context) {
					return true
				}
			}
		}
	}
	return false
}

func (c *zeroChecker) uncheckedCallResult(call *ssa.Call, result int, t types.Type, reason zeroReason, use valueUse) *zeroProblem {
	fact := c.callContract(&call.Call)
	if reason == reasonUncheckedError && optionalPayload(t) != nil && fact != nil && slices.Contains(fact.AbsentOnError, result) {
		return nil
	}
	if problem := c.failedResultProblem(t, reason, use, make(map[types.Type]valueUse)); problem != nil {
		return problem
	}
	if fact != nil {
		for _, rule := range fact.Payloads {
			if rule.Result == result {
				for _, boxed := range rule.Types {
					if boxed.SuccessOnly {
						continue
					}
					if problem := c.payloadProblem(boxed, reason, use); problem != nil {
						return problem
					}
				}
			}
		}
	}
	return nil
}

// Inert failure or absence payloads may contain a non-nil pointer to an invalid
// value. Optional absence does not make an unchecked payload valid.
// Only an absent-on-error summary makes a forwarded Optional inert on failure.
func (c *zeroChecker) failedResultProblem(t types.Type, reason zeroReason, use valueUse, seen map[types.Type]valueUse) *zeroProblem {
	use = c.useForType(t, use)
	// A custom marshaler can require a whole-value check of a type whose
	// JSON fields were already inspected elsewhere in the same result.
	if prior, checked := seen[t]; checked && (prior == wholeValue || prior == use) {
		return nil
	}
	seen[t] = use
	if problem := c.conditionalProblem(t, reason, use); problem != nil {
		return problem
	}
	switch shape := t.Underlying().(type) {
	case *types.Pointer:
		return c.failedResultProblem(shape.Elem(), reason, use, seen)
	case *types.Slice:
		return c.failedResultProblem(shape.Elem(), reason, use, seen)
	case *types.Array:
		if shape.Len() != 0 {
			if problem := c.failedResultProblem(shape.Elem(), reason, use, seen); problem != nil {
				problem.path = fieldPath("[0]", problem.path)
				return problem
			}
		}
	case *types.Map:
		if problem := c.failedResultProblem(shape.Key(), reason, wholeValue, seen); problem != nil {
			return problem
		}
		return c.failedResultProblem(shape.Elem(), reason, use, seen)
	case *types.Struct:
		for selected := range c.jsonShape.fields(t, use.json()) {
			if problem := c.failedResultProblem(selected.field.Type(), reason, use.forField(selected), seen); problem != nil {
				problem.path = fieldPath(selected.path, problem.path)
				return problem
			}
		}
	}
	return nil
}

func (c *zeroChecker) conditionalProblem(t types.Type, reason zeroReason, use valueUse) *zeroProblem {
	if problem := c.zeroType(t, "", use); problem != nil {
		problem.reason, problem.possible = reason, true
		return problem
	}
	return nil
}

func (c *zeroChecker) memoryProblem(location address, t types.Type, point flowPoint, context flowContext, values map[valueVisit]bool, seen map[memoryVisit]bool) *zeroProblem {
	return c.memoryAtProblem(location, t, point, point, context, values, seen)
}

// A copied value is read at point. Its referenced storage is observed at use,
// so copying a struct or slice header does not freeze its backing contents.
func (c *zeroChecker) memoryAtProblem(location address, t types.Type, point, use flowPoint, context flowContext, values map[valueVisit]bool, seen map[memoryVisit]bool) *zeroProblem {
	if !context.possible || c.work.exhausted() || !c.interestingType(t) {
		return nil
	}
	if c.storageReadFact(location, t, point, context) == notZero {
		return nil
	}
	if c.validZeroStorage(location, t) {
		return nil
	}
	context.use = c.useForType(t, context.use)
	if optionalPayload(t) != nil {
		// Follow whole-value writes and generic factories, without inspecting
		// the inactive private payload as an independently required field.
		return c.memoryHistoryProblem(location, t, point, use, context, values, seen, fieldWrites{})
	}
	if array, ok := t.Underlying().(*types.Array); ok && c.policies.lookup(t) == nil {
		view := collectionView{storage: location, element: array.Elem(), end: array.Len()}
		return c.collectionAtProblem(view, point, use, context, values, nil, make(map[collectionVisit]bool))
	}
	if p := c.policies.lookup(t); p == nil || p.fact.ZeroValid {
		if structure, ok := t.Underlying().(*types.Struct); ok {
			for selected := range c.jsonShape.fields(t, context.use.json()) {
				// History already charges for following leaf writes. Charge
				// for each expansion too, including branches with no history.
				if !c.work.take() {
					break
				}
				if child, read, known := c.fieldStorage(location, structure, selected, point, use); known {
					childContext := context
					childContext.use = context.use.forField(selected)
					if problem := c.memoryAtProblem(child, selected.field.Type(), read, use, childContext, values, seen); problem != nil {
						problem.path = fieldPath(selected.path, problem.path)
						return problem
					}
				}
			}
			return nil
		}
	}
	return c.memoryHistoryProblem(location, t, point, use, context, values, seen, fieldWrites{})
}

func (c *zeroChecker) fieldStorage(location address, shape *types.Struct, field structField, point, use flowPoint) (address, flowPoint, bool) {
	if !field.indirect {
		location.path = append(slices.Clone(location.path), field.indices...)
		return location, point, true
	}
	location.path = slices.Clone(location.path)
	for _, index := range field.indices[:len(field.indices)-1] {
		location.path = append(location.path, index)
		t := shape.Field(index).Type()
		if pointer, ok := t.Underlying().(*types.Pointer); ok {
			origin := c.exactStoredReference(location, point)
			root, known := c.collectionAddress(origin)
			if !known {
				return address{}, flowPoint{}, false
			}
			location, point, t = root, use, pointer.Elem()
		}
		shape = t.Underlying().(*types.Struct)
	}
	location.path = append(location.path, field.indices[len(field.indices)-1])
	return location, point, true
}

// A write to a member only affects the surrounding use if it observes that
// member. Use the same field selection as the aggregate read.
func (c *zeroChecker) projectedStorageProblem(t types.Type, path []int, use valueUse, check func(types.Type, valueUse) *zeroProblem) *zeroProblem {
	if !c.work.take() {
		return nil
	}
	if len(path) == 0 {
		return check(t, use)
	}
	use = c.useForType(t, use)
	switch shape := t.Underlying().(type) {
	case *types.Array:
		index := int64(path[0])
		if shape.Len() != 0 && index < shape.Len() {
			problem := c.projectedStorageProblem(shape.Elem(), path[1:], use, check)
			if problem != nil {
				problem.path = fieldPath(elementLabel(index), problem.path)
			}
			return problem
		}
	case *types.Struct:
		for selected := range c.jsonShape.fields(t, use.json()) {
			if !c.work.take() {
				break
			}
			if pathPrefix(path, selected.indices) {
				problem := c.projectedStorageProblem(selected.field.Type(), path[len(selected.indices):], use.forField(selected), check)
				if problem != nil {
					problem.path = fieldPath(selected.path, problem.path)
				}
				return problem
			}
		}
	}
	return nil
}

// Guard facts describe the observation above. Once an intervening effect rules
// out that proof, tracing earlier storage must not reapply it before the effect.
func (c *zeroChecker) memoryHistoryProblem(location address, t types.Type, point, use flowPoint, context flowContext, values map[valueVisit]bool, seen map[memoryVisit]bool, fields fieldWrites) *zeroProblem {
	visit := memoryVisit{point, location.root, pathKey(location.path), context.cleanup.first}
	if seen[visit] || !c.work.take() {
		return nil
	}
	seen[visit] = true
	defer delete(seen, visit)
	var members *fieldWrites
	if _, aggregate := t.Underlying().(*types.Struct); aggregate && c.policies.lookup(t) != nil {
		members = &fields
	}
	for index := point.index - 1; index >= 0; index-- {
		if !c.work.take() {
			return nil
		}
		instruction := point.block.Instrs[index]
		if allocation, ok := instruction.(ssa.Value); ok && allocation == location.root && !borrowedRoot(allocation) {
			if source, call, result, known := c.rootSource(allocation); known {
				problem := c.pointeeSourceProblem(source, call, result, location.path, t, use, context, values)
				return c.afterFieldWrites(problem, fields, t, context.use)
			}
			if call, ok := allocation.(*ssa.Call); ok && len(location.path) > 0 && location.path[0] >= 0 {
				if effect, known := c.appendEffect(&call.Call, context); known && effect.backing == appendAllocates {
					source, offset := effect.before, int64(location.path[0])
					if prefix := source.size(); offset >= prefix {
						offset -= prefix
						source = effect.added
					}
					if end := source.size(); end >= 0 && offset >= end {
						return nil
					}
					slot := source.storage
					slot.path = append(slices.Clone(slot.path), int(source.start+offset))
					slot.path = append(slot.path, location.path[1:]...)
					problem := c.memoryAtProblem(slot, t, flowPoint{point.block, index}, use, context, values, seen)
					return c.afterFieldWrites(problem, fields, t, context.use)
				}
			}
			switch allocation.(type) {
			case *ssa.Call, *ssa.Extract:
				// An opaque factory establishes the initial contents of its result.
				return c.afterFieldWrites(nil, fields, t, context.use)
			}
			problem := c.zeroType(t, "", context.use)
			if problem == nil {
				return nil
			}
			problem.reason = reasonZeroStorage
			if fields.possiblyNonzero {
				problem = problem.uncertain()
			}
			reference := c.valueReference(location.root, location.path)
			return problem.withValue(reference.expression).
				step("source", allocation.Pos(), "storage "+reference.describe("unnamed storage")+" starts at zero")
		}
		before := flowPoint{point.block, index}
		if store, ok := instruction.(*ssa.Store); ok {
			destination, known := c.collectionAddress(store.Addr)
			if known && destination.root == location.root {
				if pathPrefix(location.path, destination.path) && !slices.Contains(destination.path, -1) {
					remaining := location.path[len(destination.path):]
					problem := c.problem(store.Val, remaining, t, use, context, values)
					if problem = c.afterFieldWrites(problem, fields, t, context.use); problem != nil {
						return problem.step("assignment", store.Pos(), "assign to "+c.storageName(location.root, location.path))
					}
					return nil
				}
				if len(destination.path) <= len(location.path) && storagePathsOverlap(location.path, destination.path) {
					remaining := location.path[len(destination.path):]
					if problem := c.problem(store.Val, remaining, t, use, context, values); problem != nil {
						return problem.uncertain().step("assignment", store.Pos(), "assign to a possibly overlapping element")
					}
					// A dynamic store can also leave the earlier value intact.
					return c.memoryHistoryProblem(location, t, before, use, context, values, seen, fields).uncertain()
				}
				// A populated field makes the containing protected value nonzero.
				// Its constructor remains responsible for all other invariants.
				if pathPrefix(destination.path, location.path) {
					overlaps, replaced := false, false
					for _, written := range fields.targets {
						if !c.work.take() {
							return c.conditionalProblem(t, reasonInputMayBeZero, context.use)
						}
						if written.covers(destination) {
							replaced = true
							break
						}
						overlaps = overlaps || written.overlaps(destination)
					}
					if !replaced {
						state := c.valueTruth(store.Val, context, make(map[ssa.Value]bool))
						if state == notZero && !overlaps {
							return nil
						}
						fields.record(mutationTarget{address: destination}, state != isZero, store.Pos())
					}
				}
			}
			if known && borrowedScalarMayAlias(location, destination, context) {
				detail := "write through a pointer parameter that may alias " + c.storageName(location.root, location.path)
				if problem := c.problem(store.Val, nil, t, before, context, values); problem != nil {
					return problem.uncertain().step("mutation", store.Pos(), detail)
				}
				return c.memoryHistoryProblem(location, t, before, use, context, values, seen, fields).uncertain().
					step("mutation", store.Pos(), detail)
			}
		}
		if sharedStorage(location.root) && storageHandoff(instruction) &&
			c.storageAffectedByHandoff(mutationTarget{address: location}, flowPoint{point.block, index + 1}) {
			if c.work.exhausted() {
				return nil // An unfinished reachability search supplies no zero evidence.
			}
			problem := c.failedResultProblem(t, reasonInputMayBeZero, context.use, make(map[types.Type]valueUse))
			if problem == nil {
				problem = c.memoryHistoryProblem(location, t, before, use, context, values, seen, fields).uncertain()
			}
			return problem.withValue(c.valueName(location.root, location.path)).
				step("mutation", instructionPosition(instruction, before), "shared storage may change during synchronization")
		}
		switch instruction.(type) {
		case ssa.CallInstruction, *ssa.RunDefers, *ssa.Panic:
		default:
			continue
		}
		for execution := range c.executedCallsAt(instruction, before, context) {
			call, before, context := execution.call, execution.before, execution.context
			_, asynchronous := call.(*ssa.Go)
			conditional := execution.conditional || asynchronous
			pos := mutationPosition(call, before)
			if !conditional && c.decoderInitializes(call, location, t, before, context) {
				return c.afterFieldWrites(nil, fields, t, context.use)
			}
			if reason, _ := c.decoderInvalidation(call, mutationTarget{address: location}, t, before, context, members); reason != "" {
				problem := c.failedResultProblem(t, reason, context.use, make(map[types.Type]valueUse))
				if problem == nil {
					problem = c.memoryHistoryProblem(location, t, before, use, context, values, seen, fields).uncertain()
				}
				detail := " may leave partially decoded state without checked success"
				if reason == reasonInputMayBeZero {
					detail = " decodes into storage without establishing its domain contract"
				}
				return problem.withValue(c.valueName(location.root, location.path)).
					step("mutation", pos, c.callName(call.Common())+detail)
			}
			if problem, definite, overlaps := c.collectionWriteProblem(execution, location, t, use, values, seen); overlaps {
				if definite {
					return c.afterFieldWrites(problem, fields, t, context.use)
				}
				if problem != nil {
					return problem.uncertain()
				}
				return c.memoryHistoryProblem(location, t, before, use, context, values, seen, fields).uncertain()
			}
			if written, known := c.zeroedMembers(execution, location); known {
				fields.record(written, false, pos)
			}
			effect := c.callMutation(call.Common(), location, before)
			if conditional && effect != mutationReadOnly {
				// A reachable single defer has no other cleanup that could repair
				// its zero write. Keep that write as a possible outcome.
				if effect != mutationZero || !execution.conditional || len(c.functionDefers(call.Parent())) != 1 {
					effect = mutationUnknown
				}
			}
			switch effect {
			case mutationZero:
				problem := c.zeroType(t, "", context.use).withValue(c.valueName(location.root, location.path)).step("source", pos, "helper writes zero")
				if conditional {
					if problem == nil {
						continue
					}
					return problem.uncertain().step("mutation", pos, "conditional zero write by "+c.callName(call.Common()))
				}
				return problem.step("mutation", pos, "definite zero write by "+c.callName(call.Common()))
			case mutationNonzero:
				return nil
			case mutationUnknown:
				if _, synchronous := call.(*ssa.Call); synchronous {
					if problem, proven := c.iteratorGuardedWrite(call.Common(), location, t, before, context); proven {
						return c.afterFieldWrites(problem, fields, t, context.use)
					}
				}
				prior := c.memoryHistoryProblem(location, t, before, use, context, values, seen, fields)
				if prior == nil && !storageHasDomainContract(location, t) {
					prior = c.conditionalProblem(t, reasonInputMayBeZero, context.use).step("source", location.root.Pos(), "raw storage "+c.storageName(location.root, location.path)+" has no domain construction contract")
				}
				if prior == nil {
					return nil
				}
				return prior.afterUnknownMutation(pos, c.callName(call.Common()), c.storageName(location.root, location.path))
			}
		}
	}
	var alternatives zeroAlternatives
	for index, predecessor := range point.block.Preds {
		if c.work.exhausted() {
			return alternatives.problem().uncertain()
		}
		edge := c.edgeContext(context, point.block, index)
		if !edge.possible {
			continue
		}
		if len(location.path) > 1 && location.path[0] >= 0 {
			if view, known := c.collectionOf(location.root); known && sameStorage(view.storage, address{root: location.root}) {
				view.start = int64(location.path[0])
				view.end = view.start + 1
				if fill := c.filledByLoop(view, location.path[1:], t, predecessor, point.block, use, context.use, values); fill.complete {
					alternatives.add(c.afterFieldWrites(nil, fields, t, context.use))
					continue
				}
			}
		}
		end := flowPoint{predecessor, len(predecessor.Instrs)}
		if alternatives.add(c.memoryHistoryProblem(location, t, end, use, edge, values, seen, fields)) {
			break
		}
	}
	return alternatives.problem()
}

func (fields *fieldWrites) record(target mutationTarget, possiblyNonzero bool, pos token.Pos) {
	fields.targets = append(fields.targets, target)
	fields.possiblyNonzero = fields.possiblyNonzero || possiblyNonzero
	if !fields.latest.IsValid() {
		fields.latest = pos
	}
}

func (c *zeroChecker) afterFieldWrites(problem *zeroProblem, fields fieldWrites, t types.Type, use valueUse) *zeroProblem {
	if len(fields.targets) == 0 {
		return problem
	}
	if problem == nil {
		// A whole-value proof leaves the nonzero fields unknown. A later
		// write can replace the fields that supported the proof.
		return c.conditionalProblem(t, reasonInputMayBeZero, use).
			step("mutation", fields.latest, "a later field write can overwrite the nonzero contents")
	}
	if fields.possiblyNonzero {
		return problem.uncertain()
	}
	return problem
}

func mutationPosition(call ssa.CallInstruction, point flowPoint) token.Pos {
	if pos := call.Pos(); pos.IsValid() {
		return pos
	}
	for _, argument := range call.Common().Args {
		if closure, ok := argument.(*ssa.MakeClosure); ok {
			if function, ok := closure.Fn.(*ssa.Function); ok && function.Synthetic == "range-over-func yield" {
				return function.Pos()
			}
		}
	}
	return instructionPosition(call, point)
}

func storageHasDomainContract(location address, target types.Type) bool {
	_, pointer := location.root.Type().Underlying().(*types.Pointer)
	return pointer && types.Identical(storageType(location), target)
}

func storageType(location address) types.Type {
	t := location.root.Type()
	if pointer, ok := t.Underlying().(*types.Pointer); ok {
		t = pointer.Elem()
	}
	for _, index := range location.path {
		switch parent := t.Underlying().(type) {
		case *types.Struct:
			if index < 0 || index >= parent.NumFields() {
				return nil
			}
			t = parent.Field(index).Type()
		case *types.Array:
			t = parent.Elem()
		case *types.Slice:
			t = parent.Elem()
		default:
			return nil
		}
	}
	return t
}

func (c *zeroChecker) interestingType(t types.Type) bool {
	if interesting, found := c.interesting[t]; found {
		return interesting
	}
	interesting := c.containsDomainType(t, make(map[types.Type]bool))
	c.interesting[t] = interesting
	return interesting
}

func (c *zeroChecker) containsDomainType(t types.Type, seen map[types.Type]bool) bool {
	if interesting, found := c.interesting[t]; found {
		return interesting
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	interesting := false
	if p := c.policies.lookup(t); p != nil && !p.fact.ZeroValid {
		interesting = true
	} else {
		switch t := t.Underlying().(type) {
		case *types.Interface, *types.Signature:
			interesting = true
		case *types.Pointer:
			interesting = c.containsDomainType(t.Elem(), seen)
		case *types.Slice:
			interesting = c.containsDomainType(t.Elem(), seen)
		case *types.Array:
			interesting = c.containsDomainType(t.Elem(), seen)
		case *types.Map:
			interesting = c.containsDomainType(t.Key(), seen) || c.containsDomainType(t.Elem(), seen)
		case *types.Struct:
			for field := range t.Fields() {
				interesting = c.containsDomainType(field.Type(), seen) || interesting
			}
		}
	}
	return interesting
}

func addressOf(value ssa.Value) (address, bool) {
	switch value := value.(type) {
	case *ssa.Call, *ssa.Extract:
		if _, pointer := value.Type().Underlying().(*types.Pointer); pointer {
			return address{root: value}, true
		}
	case *ssa.Alloc, *ssa.MakeSlice, *ssa.Parameter, *ssa.FreeVar, *ssa.Global:
		return address{root: value}, true
	case *ssa.FieldAddr:
		if location, ok := addressOf(value.X); ok {
			location.path = append(location.path, value.Field)
			return location, true
		}
	case *ssa.ChangeType:
		return addressOf(value.X)
	case *ssa.IndexAddr:
		if index, ok := value.Index.(*ssa.Const); ok && index.Value != nil {
			if location, ok := addressOf(value.X); ok {
				location.path = append(location.path, int(index.Int64()))
				return location, true
			}
		}
	}
	return address{}, false
}

// instructionPoint finds the index by scanning the block. Repeated lookups
// can be quadratic in large blocks. A per-block index could amortize those
// scans if they become significant in profiles.
func instructionPoint(instruction ssa.Instruction) flowPoint {
	block := instruction.Block()
	for index, candidate := range block.Instrs {
		if candidate == instruction {
			return flowPoint{block, index}
		}
	}
	return flowPoint{block, len(block.Instrs)}
}

func pathPrefix(path, prefix []int) bool {
	return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
}

func pathKey(path []int) string {
	var text strings.Builder
	for _, index := range path {
		text.WriteByte('.')
		text.WriteString(strconv.Itoa(index))
	}
	return text.String()
}
