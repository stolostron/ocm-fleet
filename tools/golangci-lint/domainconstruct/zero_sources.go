package domainconstruct

import (
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

func (c *zeroChecker) resultSource(call *ssa.CallCommon, result int) (valueSource, bool) {
	if fact := c.callContract(call); fact != nil {
		for _, source := range fact.Sources {
			if source.Result == result {
				return source.Value, true
			}
		}
	}
	return valueSource{}, false
}

func (c *zeroChecker) callResultProblem(call *ssa.Call, result int, path []int, t types.Type, point flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	if source, ok := c.resultSource(&call.Call, result); ok {
		return c.sourceProblem(source, call, result, path, t, point, context, seen)
	}
	return nil
}

func (c *zeroChecker) sourceProblem(source valueSource, call *ssa.Call, result int, path []int, t types.Type, point flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	context.use = c.useForType(t, context.use)
	switch source.Kind {
	case sourceZero:
		return c.zeroType(t, "", context.use)
	case sourceParameter:
		// Arguments and receivers are checked at the call. Re-reporting their
		// origin through an identity or field accessor would duplicate that use.
		// A raw argument converted into a domain result has no such contract.
		if argument := contractArgument(&call.Call, source.Parameter); argument != nil {
			projection := append(append([]int(nil), source.Path...), path...)
			if original := projectedType(argument.Type(), projection); original != nil && !types.Identical(original, t) {
				_, scalar := original.Underlying().(*types.Basic)
				_, pointer := argument.Type().Underlying().(*types.Pointer)
				if scalar && pointer && len(projection) != 0 && types.Identical(original.Underlying(), t.Underlying()) {
					if location, known := c.collectionAddress(argument); known {
						location.path = append(location.path, projection...)
						if types.Identical(storageType(location), original) {
							return c.memoryAtProblem(location, t, instructionPoint(call), point, context, seen, make(map[memoryVisit]bool))
						}
					}
				}
				return c.problem(argument, projection, t, point, context, seen)
			}
		}
		return nil
	case sourcePointer:
		if pointer, ok := t.Underlying().(*types.Pointer); ok {
			return c.memoryProblem(address{root: callResultValue(call, result), path: path}, pointer.Elem(), point, context, seen, make(map[memoryVisit]bool))
		}
	case sourceSlice:
		if value := callResultValue(call, result); value != nil {
			if slice, ok := value.Type().Underlying().(*types.Slice); ok {
				if view, ok := c.sliceSourceView(source, call, value, slice, context); ok {
					return c.collectionStorageProblem(view, point, context, seen, nil, make(map[collectionVisit]bool))
				}
			}
		}
	case sourceFields:
		if len(path) != 0 {
			if path[0] < len(source.Values) {
				return c.sourceProblem(source.Values[path[0]], call, result, path[1:], t, point, context, seen)
			}
			return nil
		}
		if payload := optionalPayload(t); payload != nil && len(source.Values) == 2 {
			// The canonical fields are value and present. A false flag leaves
			// the payload inert; a present or unknown flag requires valid T.
			// This also checks imported generic factories that call Some.
			if source.Values[1].Kind == sourceZero {
				return nil
			}
			return c.sourceProblem(source.Values[0], call, result, nil, payload, point, context, seen)
		}
		if _, ok := t.Underlying().(*types.Struct); ok {
			for selected := range c.jsonShape.fields(t, context.use.json()) {
				index := selected.indices[0]
				if index < len(source.Values) && !selected.indirect {
					if problem := c.sourceProblem(source.Values[index], call, result, selected.indices[1:], selected.field.Type(), point, context, seen); problem != nil {
						problem.path = fieldPath(selected.path, problem.path)
						return problem
					}
				}
			}
		}
	case sourceChoice:
		var alternatives zeroAlternatives
		for _, alternative := range source.Values {
			if alternatives.add(c.sourceProblem(alternative, call, result, path, t, point, context, seen)) {
				break
			}
		}
		return alternatives.problem().step("branch", call.Pos(), "generic helper selects an alternative result")
	case sourceConversion:
		if len(source.Values) != 0 {
			operand := source.Values[0]
			if basic, ok := t.Underlying().(*types.Basic); ok && basic.Info()&types.IsString != 0 {
				if integerSource(operand, &call.Call, path) {
					return nil // An integer conversion always produces a one-rune string.
				}
				if len(path) == 0 && c.emptyStringSliceSource(operand, &call.Call, context) {
					return c.zeroType(t, "", context.use).step("conversion", call.Pos(), "converting an empty slice produces an empty string")
				}
			}
			if problem, handled := c.numericConversionProblem(operand, &call.Call, path, t, context.use); handled {
				return problem
			}
			return c.sourceProblem(operand, call, result, path, t, point, context, seen).
				step("conversion", call.Pos(), "generic helper converts raw representation to "+t.String())
		}
	}
	return nil
}

func integerSource(source valueSource, call *ssa.CallCommon, path []int) bool {
	switch source.Kind {
	case sourceZero:
		return source.ZeroKind == constant.Int
	case sourceParameter:
		if argument := contractArgument(call, source.Parameter); argument != nil {
			projection := append(append([]int(nil), source.Path...), path...)
			if actual := projectedType(argument.Type(), projection); actual != nil {
				basic, ok := actual.Underlying().(*types.Basic)
				return ok && basic.Info()&types.IsInteger != 0
			}
		}
	}
	return false
}

func (c *zeroChecker) emptyStringSliceSource(source valueSource, call *ssa.CallCommon, context flowContext) bool {
	if source.Kind != sourceParameter || len(source.Path) != 0 {
		return false
	}
	argument := contractArgument(call, source.Parameter)
	if argument == nil {
		return false
	}
	slice, ok := collectionOperandShape(argument.Type()).(*types.Slice)
	if !ok {
		return false
	}
	element, basic := slice.Elem().Underlying().(*types.Basic)
	if !basic || element.Kind() != types.Byte && element.Kind() != types.Rune {
		return false
	}
	view, known := c.collectionOfIn(argument, context)
	return known && boundedView(view, context).size() == 0
}

func (c *zeroChecker) numericConversionProblem(source valueSource, call *ssa.CallCommon, path []int, target types.Type, use valueUse) (*zeroProblem, bool) {
	if source.Kind != sourceParameter || len(source.Path)+len(path) != 0 || c.pass.TypesSizes == nil {
		return nil, false
	}
	argument := contractArgument(call, source.Parameter)
	if argument == nil {
		return nil, false
	}
	from, basicFrom := argument.Type().Underlying().(*types.Basic)
	to, basicTo := target.Underlying().(*types.Basic)
	if !basicFrom || !basicTo || to.Info()&types.IsInteger == 0 {
		return nil, false
	}
	if from.Info()&types.IsFloat != 0 {
		if literal, ok := argument.(*ssa.Const); ok && literal.Value != nil &&
			constant.Compare(literal.Value, token.GTR, constant.MakeInt64(-1)) &&
			constant.Compare(literal.Value, token.LSS, constant.MakeInt64(1)) {
			return c.zeroType(target, "", use), true // Integer conversion discards the fraction.
		}
		return nil, false
	}
	if from.Info()&types.IsInteger == 0 {
		return nil, false
	}
	sizes := c.pass.TypesSizes
	if sizes.Sizeof(target) >= sizes.Sizeof(argument.Type()) {
		return nil, false
	}
	if literal, ok := argument.(*ssa.Const); ok && literal.Value != nil {
		one := constant.MakeInt64(1)
		width := uint(sizes.Sizeof(target) * 8)
		mask := constant.BinaryOp(constant.Shift(one, token.SHL, width), token.SUB, one)
		if constantZero(constant.BinaryOp(literal.Value, token.AND, mask)) {
			return c.zeroType(target, "", use), true
		}
		return nil, true
	}
	return c.conditionalProblem(target, reasonConversion, use), true
}

func (c *zeroChecker) sourceSliceView(call *ssa.Call, result int, value ssa.Value, context flowContext) (collectionView, bool) {
	source, ok := c.resultSource(&call.Call, result)
	if !ok {
		return collectionView{}, false
	}
	slice, ok := value.Type().Underlying().(*types.Slice)
	if !ok {
		return collectionView{}, false
	}
	view, known := c.sliceSourceView(source, call, value, slice, context)
	if !known || c.resultStatusesChecked(call, result, context) {
		return view, known
	}
	// A successful result's allocation may have a different length and
	// capacity from a failed or absent result. Header facts cover every return.
	// The view still uses the call result as its backing root. If failure
	// can return fallback storage, the contents walk also needs those
	// possible roots.
	view.capacity, view.length, view.lengthBase = capacityBounds{max: -1}, nil, 0
	view.setLengthBounds(0, -1)
	if length, known := c.callResultLength(call, result); known {
		view = c.sliceViewWithLength(view, call, length, context)
	}
	return view, true
}

func (c *zeroChecker) resultStatusesChecked(call *ssa.Call, result int, context flowContext) bool {
	results := call.Call.Signature().Results()
	if results.Len() < 2 {
		return true
	}
	for index := range results.Len() {
		if index != result && c.errorStatus(results.At(index).Type()) &&
			(!context.possible || !c.tupleGuardChecked(call, index, isZero, context)) {
			return false
		}
	}
	return result != 0 || !c.contracts.hasPresence(callObject(&call.Call)) ||
		context.possible && c.tupleGuardChecked(call, 1, notZero, context)
}

func (c *zeroChecker) sliceSourceView(source valueSource, call *ssa.Call, value ssa.Value, slice *types.Slice, context flowContext) (collectionView, bool) {
	view := collectionView{storage: address{root: value}, element: slice.Elem(), value: value}
	if source.Kind == sourceZero {
		return view, true
	}
	if source.Kind == sourceChoice {
		for index, alternative := range source.Values {
			child, ok := c.sliceSourceView(alternative, call, value, slice, context)
			if !ok || c.work.exhausted() {
				return collectionView{}, false
			}
			if index == 0 {
				view = child
				continue
			}
			longest := int64(-1)
			if view.end >= 0 && child.end >= 0 {
				longest = max(view.size(), child.size())
			}
			view.setLengthBounds(min(view.guaranteedSize(), child.guaranteedSize()), longest)
			view.capacity.min = min(view.capacity.min, child.capacity.min)
			if view.capacity.max < 0 || child.capacity.max < 0 {
				view.capacity.max = -1
			} else {
				view.capacity.max = max(view.capacity.max, child.capacity.max)
			}
			if !sameLength(view.length, child.length) || view.lengthBase != child.lengthBase {
				view.length = nil
			}
		}
		return view, true
	}
	if source.Kind != sourceSlice {
		return collectionView{}, false
	}
	length := source.Length
	if length.Constant < 0 && length.Parameter < 0 {
		// The header fact can still retain the length of a forwarded allocation.
		result := 0
		if extract, ok := value.(*ssa.Extract); ok {
			result = extract.Index
		}
		if bound, known := c.callResultLength(call, result); known {
			length = bound
		}
	}
	view.capacity.max = -1
	return c.sliceViewWithLength(view, call, length, context), true
}

func (c *zeroChecker) callResultLength(call *ssa.Call, result int) (sourceLength, bool) {
	if fact := c.callContract(&call.Call); fact != nil {
		for _, bound := range fact.Lengths {
			if bound.Result == result {
				return bound.Length, true
			}
		}
	}
	return sourceLength{}, false
}

func (c *zeroChecker) sliceViewWithLength(view collectionView, call *ssa.Call, length sourceLength, context flowContext) collectionView {
	view.setLengthBounds(length.Constant, length.Constant)
	if length.Parameter >= 0 {
		argument := contractArgument(&call.Call, length.Parameter)
		if length.FromLen {
			if original, ok := c.collectionOfIn(argument, context); ok {
				view.setLengthBounds(original.guaranteedSize(), original.size())
				view.length = original.length
				view.lengthBase = original.lengthBase - original.start
			}
		} else if length, known := integerValue(argument); known {
			view.end = length
		} else {
			view.end, view.length = -1, argument
		}
	}
	return view
}

func callResultValue(call *ssa.Call, result int) ssa.Value {
	if _, tuple := call.Type().(*types.Tuple); tuple {
		if references := call.Referrers(); references != nil {
			for _, reference := range *references {
				if extract, ok := reference.(*ssa.Extract); ok && extract.Index == result {
					return extract
				}
			}
		}
	}
	return call
}

func (c *zeroChecker) rootSource(root ssa.Value) (valueSource, *ssa.Call, int, bool) {
	if call, result, ok := resultProducer(root); ok {
		source, known := c.resultSource(&call.Call, result)
		return source, call, result, known
	}
	return valueSource{}, nil, 0, false
}

func resultProducer(value ssa.Value) (*ssa.Call, int, bool) {
	switch value := value.(type) {
	case *ssa.Call:
		return value, 0, true
	case *ssa.Extract:
		if call, ok := value.Tuple.(*ssa.Call); ok {
			return call, value.Index, true
		}
	}
	return nil, 0, false
}

func (c *zeroChecker) pointeeSourceProblem(source valueSource, call *ssa.Call, result int, path []int, t types.Type, point flowPoint, context flowContext, seen map[valueVisit]bool) *zeroProblem {
	if source.Kind == sourcePointer && len(source.Values) == 1 {
		return c.sourceProblem(source.Values[0], call, result, path, t, point, context, seen)
	}
	if source.Kind == sourceChoice {
		var alternatives zeroAlternatives
		for _, alternative := range source.Values {
			if alternatives.add(c.pointeeSourceProblem(alternative, call, result, path, t, point, context, seen)) {
				break
			}
		}
		return alternatives.problem().step("branch", call.Pos(), "generic helper selects an alternative result")
	}
	return nil
}

func freshSource(source valueSource) bool {
	switch source.Kind {
	case sourceZero, sourcePointer, sourceSlice:
		return true
	case sourceChoice:
		for _, alternative := range source.Values {
			if !freshSource(alternative) {
				return false
			}
		}
		return true
	}
	return false
}
