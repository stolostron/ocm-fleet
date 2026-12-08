package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/exp/typeparams"
)

func (c *checker) checkCallTransfers(call *ast.CallExpr, ancestors []ast.Node) {
	callee := expressionObject(c.pass.TypesInfo, call.Fun)
	if builtin, ok := callee.(*types.Builtin); ok {
		switch builtin.Name() {
		case "clear":
			if !c.emptyTransferOperand(call.Args[0]) {
				c.checkWrite(call.Args[0], ancestors, referenceWrite)
			}
			return
		case "delete":
			c.checkWrite(call.Args[0], ancestors, referenceWrite)
		case "copy":
			if c.copyMayWrite(call) {
				c.checkWrite(call.Args[0], ancestors, referenceWrite)
				if reach := c.borrowedStorage(call.Args[0]); reach != storageLocal {
					bounds := c.sliceLengthForBinding(call.Args[0])
					if bounds.length == unknownSliceBound || c.sliceLength(call.Args[1]) == unknownSliceBound {
						reach = storagePossiblyBorrowed // Either operand can make the copy empty.
					}
					c.checkTransferredReferences(call.Args[1], bounds.maxLength, ancestors, "copy", reach)
				}
			}
			return
		case "append":
			if c.identityAppendSource(call) != nil && call.Ellipsis.IsValid() {
				return
			}
			if c.appendMayWrite(call) && c.appendLength(call) != 0 {
				reuse := c.appendBackingReach(call)
				if reuse != storageLocal {
					access := referenceWrite
					if reuse == storagePossiblyBorrowed {
						access = possibleReferenceWrite
					}
					c.checkWrite(call.Args[0], ancestors, access)
				}
				if reach := c.borrowedStorage(call.Args[0]); reach != storageLocal && reuse != storageLocal {
					if reuse == storagePossiblyBorrowed {
						reach = storagePossiblyBorrowed
					}
					if call.Ellipsis.IsValid() {
						c.checkTransferredReferences(call.Args[1], unknownSliceBound, ancestors, "append", reach)
					} else {
						for _, element := range call.Args[1:] {
							c.checkEscapingStorageAt(element, ancestors, "append", reach)
						}
					}
				}
			}
			if call.Ellipsis.IsValid() {
				return // A spread already has the destination element type, or appends string bytes.
			}
		default:
			return
		}
	}
	signature, ok := operandUnderlying(c.pass.TypesInfo.TypeOf(call.Fun)).(*types.Signature)
	if !ok || len(call.Args) == 0 {
		return
	}
	count := len(call.Args)
	if tuple, ok := c.pass.TypesInfo.TypeOf(call.Args[0]).(*types.Tuple); ok {
		count = tuple.Len()
	}
	parameters := signature.Params()
	c.checkTransfers(call.Args, count, func(index int) types.Type {
		if signature.Variadic() && index >= parameters.Len()-1 && !call.Ellipsis.IsValid() {
			return parameters.At(parameters.Len() - 1).Type().Underlying().(*types.Slice).Elem()
		}
		return parameters.At(index).Type()
	}, ancestors)
	if _, builtin := callee.(*types.Builtin); !builtin && count == len(call.Args) {
		c.checkCallExposure(call, callee, signature, ancestors)
	}
}

func (c *checker) checkCallExposure(call *ast.CallExpr, callee types.Object, signature *types.Signature, ancestors []ast.Node) {
	function, named := callee.(*types.Func)
	opaque := !named
	offset := 0
	if selector, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
		if selection := c.pass.TypesInfo.Selections[selector]; selection != nil {
			opaque = opaque || interfaceValueType(selection.Recv())
			if selection.Kind() == types.MethodExpr {
				offset = 1
			}
		}
	}
	var fact *functionContract
	if named {
		fact = c.contracts.functions[function.Origin()]
	}
	for index, argument := range call.Args {
		parameter := min(index, signature.Params().Len()-1) - offset
		if opaque || fact.effectForParameter(parameter).Publishes {
			c.checkEscapingStorage(argument, ancestors, "argument")
		}
	}
}

func (c *checker) copyMayWrite(call *ast.CallExpr) bool {
	// A tuple-producing call has no directly selected destination.
	return len(call.Args) == 2 && c.sliceLengthForBinding(call.Args[0]).maxLength != 0 && c.sliceLengthForBinding(call.Args[1]).maxLength != 0
}

func (c *checker) checkTransferredReferences(source ast.Expr, count int64, ancestors []ast.Node, operation string, reach storageReach) {
	slice, ok := operandUnderlying(c.pass.TypesInfo.TypeOf(source)).(*types.Slice)
	if !ok || !ownershipBearingValue(slice.Elem()) {
		return
	}
	if literal, ok := c.withoutStorageWrappers(source).(*ast.CompositeLit); ok {
		index := int64(0)
		for _, element := range literal.Elts {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				index = c.sliceBound(pair.Key, unknownSliceBound)
				element = pair.Value
			}
			if count == unknownSliceBound || index < count {
				c.checkEscapingStorageAt(element, ancestors, operation, reach)
			}
			index++
		}
		return
	}
	if owner := c.sliceElementsOwner(source, count, ancestors); owner.policy != nil {
		c.reportMutableExposure(source, owner, operation, reach)
	}
}

func (c *checker) appendMayWrite(call *ast.CallExpr) bool {
	if len(call.Args) < 2 {
		return false // A tuple has no directly selected destination.
	}
	destination := c.withoutStorageWrappers(call.Args[0])
	info := c.pass.TypesInfo
	if view, ok := destination.(*ast.SliceExpr); ok && view.Max != nil {
		if c.equalSliceBounds(view, view.High, view.Max) {
			return false
		}
		high, max := info.Types[view.High].Value, info.Types[view.Max].Value
		if high != nil && max != nil {
			added := c.appendCount(call)
			spare := constant.BinaryOp(max, token.SUB, high)
			if added != nil && constant.Compare(added, token.GTR, spare) {
				return false
			}
		}
	}
	return !c.zeroCapacitySlice(destination)
}

func (c *checker) appendCount(call *ast.CallExpr) constant.Value {
	if !call.Ellipsis.IsValid() {
		return constant.MakeInt64(int64(len(call.Args) - 1))
	}
	info := c.pass.TypesInfo
	source := c.withoutStorageWrappers(call.Args[1])
	switch source := source.(type) {
	case *ast.CompositeLit:
		var length, index int64
		for _, element := range source.Elts {
			if pair, keyed := element.(*ast.KeyValueExpr); keyed {
				var known bool
				index, known = constant.Int64Val(info.Types[pair.Key].Value)
				if !known {
					return nil
				}
			}
			index++
			length = max(length, index)
		}
		return constant.MakeInt64(length)
	case *ast.CallExpr:
		if length := c.constantMakeLength(source); length != nil {
			return length
		}
	}
	if value := info.Types[source].Value; value != nil && value.Kind() == constant.String {
		return constant.MakeInt64(int64(len(constant.StringVal(value))))
	}
	return nil
}

func (c *checker) identityAppendSource(call *ast.CallExpr) ast.Expr {
	if builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin); ok && builtin.Name() == "append" {
		if len(call.Args) == 1 {
			if _, slice := operandUnderlying(c.pass.TypesInfo.TypeOf(call.Args[0])).(*types.Slice); slice {
				return call.Args[0]
			}
		}
		if len(call.Args) == 2 && call.Ellipsis.IsValid() && c.emptyTransferOperand(call.Args[1]) {
			return call.Args[0]
		}
	}
	return nil
}

func (c *checker) emptyTransferOperand(value ast.Expr) bool {
	value = c.withoutStorageWrappers(value)
	if c.nilStorage(value) {
		return true
	}
	switch value := value.(type) {
	case *ast.CompositeLit:
		return len(value.Elts) == 0
	case *ast.SliceExpr:
		return c.equalSliceBounds(value, value.Low, value.High) || c.zeroCapacitySlice(value)
	case *ast.CallExpr:
		if constantZero(c.constantMakeLength(value)) {
			return true
		}
	}
	return isZeroExpression(c.pass.TypesInfo, value)
}

func (c *checker) nilStorage(value ast.Expr) bool {
	info := c.pass.TypesInfo
	if info.Types[value].IsNil() {
		return true
	}
	call, ok := ast.Unparen(value).(*ast.CallExpr)
	return ok && len(call.Args) == 1 && info.Types[call.Fun].IsType() && info.Types[ast.Unparen(call.Args[0])].IsNil()
}

func (c *checker) constantMakeLength(call *ast.CallExpr) constant.Value {
	info := c.pass.TypesInfo
	if builtin, ok := expressionObject(info, call.Fun).(*types.Builtin); ok && builtin.Name() == "make" && len(call.Args) >= 2 {
		return info.Types[call.Args[1]].Value
	}
	return nil
}

func (c *checker) zeroCapacitySlice(value ast.Expr) bool {
	for view, ok := c.withoutStorageWrappers(value).(*ast.SliceExpr); ok; view, ok = c.withoutStorageWrappers(view.X).(*ast.SliceExpr) {
		// Further slicing of a zero-capacity view cannot recover capacity.
		if c.emptyCapacity(view) {
			return true
		}
	}
	return false
}

func (c *checker) checkSend(statement *ast.SendStmt, ancestors []ast.Node) {
	c.checkEscapingStorage(statement.Value, ancestors, "send")
	info := c.pass.TypesInfo
	if channel, ok := operandUnderlying(info.TypeOf(statement.Chan)).(*types.Chan); ok {
		c.checkTransfer(statement.Value, info.TypeOf(statement.Value), channel.Elem(), ancestors)
	}
}

func (c *checker) checkStoreExposure(target, value ast.Expr, ancestors []ast.Node) {
	if reach := c.storeDestination(target); reach != storageLocal {
		c.checkEscapingStorageAt(value, ancestors, "assignment", reach)
	}
}

func (c *checker) storeDestination(target ast.Expr) storageReach {
	info := c.pass.TypesInfo
	if packageVariable(storageRootVariable(info, target)) {
		return storageBorrowed
	}
	for {
		switch expression := ast.Unparen(target).(type) {
		case *ast.StarExpr:
			return c.borrowedStorage(expression.X)
		case *ast.SelectorExpr:
			if selection := info.Selections[expression]; selection != nil && selection.Indirect() {
				return c.borrowedStorage(expression.X)
			}
			target = expression.X
		case *ast.IndexExpr:
			switch operandUnderlying(info.TypeOf(expression.X)).(type) {
			case *types.Map, *types.Slice, *types.Pointer:
				return c.borrowedStorage(expression.X)
			}
			target = expression.X
		default:
			return storageLocal
		}
	}
}

// An assignment through a parameter's pointer, map, or slice reaches caller
// storage. Replacing a descriptor in a by-value parameter stays local.
func storeUsesReference(info *types.Info, target ast.Expr) bool {
	return storeUsesReferenceBelow(info, target, nil)
}

func storeUsesReferenceBelow(info *types.Info, target, stop ast.Expr) bool {
	for ast.Unparen(target) != stop {
		switch targetExpr := ast.Unparen(target).(type) {
		case *ast.StarExpr:
			return true
		case *ast.SelectorExpr:
			if selection := info.Selections[targetExpr]; selection != nil && selection.Indirect() {
				return true
			}
			target = targetExpr.X
		case *ast.IndexExpr:
			if _, sliced := ast.Unparen(targetExpr.X).(*ast.SliceExpr); !sliced {
				switch operandUnderlying(info.TypeOf(targetExpr.X)).(type) {
				case *types.Pointer, *types.Slice, *types.Map:
					return true
				}
			}
			target = targetExpr.X
		case *ast.SliceExpr:
			switch operandUnderlying(info.TypeOf(targetExpr.X)).(type) {
			case *types.Pointer, *types.Slice:
				return true
			}
			target = targetExpr.X
		default:
			return false
		}
	}
	return false
}

func (c *checker) checkLiteralTransfers(literal *ast.CompositeLit, ancestors []ast.Node) {
	info := c.pass.TypesInfo
	shape := compositeShape(info.TypeOf(literal))
	for index, element := range literal.Elts {
		value := element
		if pair, keyed := element.(*ast.KeyValueExpr); keyed {
			value = pair.Value
			if mapping, ok := shape.(*types.Map); ok {
				c.checkTransfer(pair.Key, info.TypeOf(pair.Key), mapping.Key(), ancestors)
			}
		}
		c.checkTransfer(value, info.TypeOf(value), literalElementType(info, shape, element, index), ancestors)
	}
}

func (c *checker) checkReturn(statement *ast.ReturnStmt, ancestors []ast.Node) {
	results := c.enclosingResults(ancestors)
	if len(statement.Results) == 0 {
		for result := range results.Variables() {
			if owner := c.bindingOwner(c.storageAliases[result], ancestors); owner.policy != nil {
				c.reportOwnership(statement, owner, "domainconstruct.mutable-exposure", "return", "mutable-contents",
					"do not expose mutable contents of "+owner.name+" through result "+result.Name())
			}
		}
		return
	}
	for _, result := range statement.Results {
		c.checkEscapingStorage(result, ancestors, "return")
	}
	c.checkTransfers(statement.Results, results.Len(), func(index int) types.Type {
		return results.At(index).Type()
	}, ancestors)
}

func (c *checker) checkEscapingStorage(value ast.Expr, ancestors []ast.Node, operation string) {
	c.checkEscapingStorageAt(value, ancestors, operation, storageBorrowed)
}

func (c *checker) checkEscapingStorageAt(value ast.Expr, ancestors []ast.Node, operation string, reach storageReach) {
	if owner := c.exposedStorageOwner(value, ancestors); owner.policy != nil {
		c.reportMutableExposure(value, owner, operation, reach)
		return
	}
	switch value := ast.Unparen(value).(type) {
	case *ast.CompositeLit:
		_, mapping := compositeShape(c.pass.TypesInfo.TypeOf(value)).(*types.Map)
		for _, element := range value.Elts {
			if pair, keyed := element.(*ast.KeyValueExpr); keyed {
				if mapping {
					c.checkEscapingStorageAt(pair.Key, ancestors, operation, reach)
				}
				element = pair.Value
			}
			c.checkEscapingStorageAt(element, ancestors, operation, reach)
		}
	case *ast.UnaryExpr:
		if _, literal := ast.Unparen(value.X).(*ast.CompositeLit); value.Op == token.AND && literal {
			c.checkEscapingStorageAt(value.X, ancestors, operation, reach)
		}
	case *ast.CallExpr:
		if len(value.Args) != 1 {
			return
		}
		info := c.pass.TypesInfo
		argument := value.Args[0]
		builtin, _ := expressionObject(info, value.Fun).(*types.Builtin)
		if info.Types[value.Fun].IsType() && interfaceValueType(info.TypeOf(value)) ||
			builtin != nil && builtin.Name() == "new" && info.Types[argument].IsValue() {
			c.checkEscapingStorageAt(argument, ancestors, operation, reach)
		}
	}
}

func (c *checker) reportMutableExposure(value ast.Expr, owner ownership, operation string, reach storageReach) {
	owner.possible = owner.possible || reach == storagePossiblyBorrowed
	c.reportOwnership(value, owner, "domainconstruct.mutable-exposure", operation, "mutable-contents",
		"do not expose mutable contents of "+owner.name)
}

func (c *checker) exposedStorageOwner(value ast.Expr, ancestors []ast.Node) ownership {
	if address, ok := ast.Unparen(value).(*ast.UnaryExpr); ok && address.Op == token.AND {
		if binding := c.descriptorBinding(address); binding.slotAddress != nil {
			return c.bindingOwner(binding, ancestors)
		}
		if c.descriptorVariable(address.X) != nil {
			return c.unapprovedOwner(address.X, ancestors)
		}
		if _, member := c.copiedLocation(address.X); member &&
			containsMutableStorage(c.pass.TypesInfo.TypeOf(address.X), make(map[types.Type]bool)) {
			return c.unapprovedOwner(address.X, ancestors)
		}
	}
	if base := c.storageReferenceExpression(value); base != nil {
		return c.unapprovedOwner(base, ancestors)
	}
	switch value := ast.Unparen(value).(type) {
	case *ast.Ident, *ast.SelectorExpr, *ast.IndexExpr, *ast.StarExpr, *ast.TypeAssertExpr:
		// Copying an aggregate can still return references to its contents.
		if owner := c.unapprovedOwner(value, ancestors); owner.policy != nil &&
			containsMutableStorage(c.pass.TypesInfo.TypeOf(value), make(map[types.Type]bool)) {
			return owner
		}
	}
	return ownership{}
}

func containsMutableStorage(t types.Type, cache map[types.Type]bool) bool {
	if timestampValue(t) {
		return false
	}
	if mutable, found := cache[t]; found {
		return mutable
	}
	var mutable bool
	switch shape := t.Underlying().(type) {
	case *types.Pointer, *types.Slice, *types.Map:
		return true
	case *types.Array:
		mutable = shape.Len() != 0 && containsMutableStorage(shape.Elem(), cache)
	case *types.Struct:
		for field := range shape.Fields() {
			if containsMutableStorage(field.Type(), cache) {
				mutable = true
				break
			}
		}
	}
	cache[t] = mutable
	return mutable
}

// Snapshot timestamps carry a time.Time by value. An explicit pointer to a
// timestamp still carries writable storage.
func timestampValue(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "time" && named.Obj().Name() == "Time"
}

// Preserve a view's bounds when asking what backing storage it can expose.
func (c *checker) storageReferenceExpression(value ast.Expr) ast.Expr {
	base := c.mutableStorageBase(value)
	if _, view := c.withoutStorageWrappers(value).(*ast.SliceExpr); view && base != nil {
		return value
	}
	return base
}

func (c *checker) mutableStorageBase(value ast.Expr) ast.Expr {
	info := c.pass.TypesInfo
	value = ast.Unparen(value)
	if assertion, ok := value.(*ast.TypeAssertExpr); ok {
		return c.assertedStorageBase(assertion)
	}
	// Boxing and copying an interface preserve any backing storage it holds.
	for interfaceValueType(info.TypeOf(value)) {
		switch value.(type) {
		case *ast.Ident, *ast.SelectorExpr, *ast.IndexExpr:
			return value
		}
		call, ok := value.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 || !info.Types[call.Fun].IsType() {
			return nil
		}
		value = ast.Unparen(call.Args[0])
	}
	switch operandUnderlying(info.TypeOf(value)).(type) {
	case *types.Pointer:
		switch value := c.withoutStorageWrappers(value).(type) {
		case *ast.TypeAssertExpr:
			return c.assertedStorageBase(value)
		case *ast.Ident, *ast.SelectorExpr, *ast.IndexExpr, *ast.StarExpr:
			return value
		}
		return nil
	case *types.Slice, *types.Map:
	default:
		return nil
	}
	for {
		value = c.withoutStorageWrappers(value)
		view, ok := value.(*ast.SliceExpr)
		if !ok {
			return value
		}
		if _, slice := operandUnderlying(info.TypeOf(view.X)).(*types.Slice); !slice {
			return nil // Slicing a protected array is already checked at the expression.
		}
		if c.emptyCapacity(view) {
			return nil
		}
		value = view.X
	}
}

// The syntax names the asserted type in both single-result and comma-ok forms.
func (c *checker) assertedStorageBase(assertion *ast.TypeAssertExpr) ast.Expr {
	if assertion.Type != nil {
		switch operandUnderlying(c.pass.TypesInfo.TypeOf(assertion.Type)).(type) {
		case *types.Pointer, *types.Slice, *types.Map, *types.Interface:
			return c.boxedStorageBase(assertion.X)
		}
	}
	return nil
}

func (c *checker) boxedStorageBase(source ast.Expr) ast.Expr {
	if base := c.mutableStorageBase(source); base != nil {
		return base
	}
	return source
}

// A full slice with equal low and maximum bounds exposes no backing storage.
func (c *checker) emptyCapacity(view *ast.SliceExpr) bool {
	return c.equalSliceBounds(view, view.Low, view.Max)
}

func (c *checker) equalSliceBounds(view *ast.SliceExpr, low, high ast.Expr) bool {
	if high == nil {
		return false
	}
	info := c.pass.TypesInfo
	lower, upper := info.Types[low].Value, info.Types[high].Value
	if low == nil {
		lower = constant.MakeInt64(0)
	}
	if lower != nil && upper != nil {
		return constant.Compare(lower, token.EQL, upper)
	}
	lowName, lowIdent := ast.Unparen(low).(*ast.Ident)
	highName, highIdent := ast.Unparen(high).(*ast.Ident)
	if !lowIdent || !highIdent || info.ObjectOf(lowName) != info.ObjectOf(highName) {
		return false
	}
	// Calls and receives can change a variable between reads of its value.
	for node := range ast.Preorder(view) {
		switch node := node.(type) {
		case *ast.CallExpr:
			if !info.Types[node.Fun].IsType() {
				return false
			}
		case *ast.UnaryExpr:
			if node.Op == token.ARROW {
				return false
			}
		}
	}
	return true
}

func (c *checker) observedSlice(view *ast.SliceExpr, element types.Type, ancestors []ast.Node) bool {
	for _, ancestor := range slices.Backward(ancestors) {
		if _, paren := ancestor.(*ast.ParenExpr); paren {
			continue
		}
		call, ok := ancestor.(*ast.CallExpr)
		if !ok {
			return false
		}
		builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin)
		if !ok {
			return false
		}
		switch builtin.Name() {
		case "len", "cap":
			return true
		case "clear":
			return c.emptyTransferOperand(call.Args[0])
		case "copy":
			if !c.copyMayWrite(call) {
				return true
			}
			// Copying scalar elements detaches them. A shallow copy of
			// references can still expose the protected representation.
			basic, scalar := operandUnderlying(element).(*types.Basic)
			return scalar && basic.Kind() != types.UnsafePointer && ast.Unparen(call.Args[1]) == view
		}
		break
	}
	return false
}

func (c *checker) checkRangeTransfers(statement *ast.RangeStmt, ancestors []ast.Node) {
	info := c.pass.TypesInfo
	iterated := info.TypeOf(statement.X)
	if basic, integer := operandUnderlying(iterated).(*types.Basic); integer && basic.Info()&types.IsInteger != 0 {
		if bound := info.Types[statement.X].Value; bound != nil && constant.Sign(bound) <= 0 {
			return
		}
		if key := statement.Key; key != nil && (statement.Tok != token.ASSIGN || c.checkAssignment(key, ancestors)) {
			// Integer ranges synthesize values even when Go gives the binding
			// the same type as the bound. Other ranges transfer existing values.
			if p := c.policy(info.TypeOf(key)); p != nil && !c.approved(p, ancestors) {
				c.reportConstruction(key, p)
			}
		}
		return
	}
	if statement.Tok != token.ASSIGN {
		return
	}
	key, value := rangeTypes(iterated)
	for _, binding := range []struct {
		target ast.Expr
		source types.Type
	}{{statement.Key, key}, {statement.Value, value}} {
		if binding.target != nil && c.checkAssignment(binding.target, ancestors) {
			c.checkTransfer(binding.target, binding.source, info.TypeOf(binding.target), ancestors)
		}
	}
}

func (c *checker) checkTransfers(values []ast.Expr, count int, target func(int) types.Type, ancestors []ast.Node) {
	if len(values) == 1 {
		if tuple, ok := c.pass.TypesInfo.TypeOf(values[0]).(*types.Tuple); ok {
			for index := range min(count, tuple.Len()) {
				c.checkTransfer(values[0], tuple.At(index).Type(), target(index), ancestors)
			}
			return
		}
	}
	for index, value := range values {
		c.checkTransfer(value, c.pass.TypesInfo.TypeOf(value), target(index), ancestors)
	}
}

func (c *checker) checkTransfer(value ast.Expr, source, target types.Type, ancestors []ast.Node) {
	source, target = exactOperandType(source), exactOperandType(target)
	p := c.policy(target)
	if p == nil || source == nil || types.Identical(source, target) || !types.Identical(source.Underlying(), target.Underlying()) {
		return
	}
	// Contextual scalar constants already carry the destination type. Here
	// Go kept an unnamed representation while assigning it to a named type.
	if _, named := types.Unalias(source).(*types.Named); !named && !isZeroExpression(c.pass.TypesInfo, value) && !c.approved(p, ancestors) {
		c.reportConstruction(value, p)
	}
}

func (c *checker) enclosingResults(ancestors []ast.Node) *types.Tuple {
	for _, parent := range slices.Backward(ancestors) {
		if signature := functionSignature(c.pass.TypesInfo, parent); signature != nil {
			return signature.Results()
		}
	}
	return nil
}

func functionSignature(info *types.Info, node ast.Node) *types.Signature {
	switch function := node.(type) {
	case *ast.FuncDecl:
		return info.Defs[function.Name].Type().(*types.Signature)
	case *ast.FuncLit:
		return info.TypeOf(function).(*types.Signature)
	}
	return nil
}

// A pointer element's literal can elide its address operator.
func compositeShape(t types.Type) types.Type {
	shape := operandUnderlying(t)
	if pointer, ok := shape.(*types.Pointer); ok {
		return pointer.Elem().Underlying()
	}
	return shape
}

func literalElementType(info *types.Info, shape types.Type, element ast.Expr, index int) types.Type {
	switch shape := shape.(type) {
	case *types.Struct:
		if pair, keyed := element.(*ast.KeyValueExpr); keyed {
			return info.TypeOf(pair.Key)
		}
		return shape.Field(index).Type()
	case *types.Slice:
		return shape.Elem()
	case *types.Array:
		return shape.Elem()
	case *types.Map:
		return shape.Elem()
	}
	return nil
}

func rangeTypes(t types.Type) (key, value types.Type) {
	shape := operandUnderlying(t)
	if pointer, ok := shape.(*types.Pointer); ok {
		shape = pointer.Elem().Underlying()
	}
	switch shape := shape.(type) {
	case *types.Array:
		return types.Typ[types.Int], shape.Elem()
	case *types.Slice:
		return types.Typ[types.Int], shape.Elem()
	case *types.Map:
		return shape.Key(), shape.Elem()
	case *types.Chan:
		return shape.Elem(), nil
	case *types.Basic:
		if shape.Info()&types.IsString != 0 {
			return types.Typ[types.Int], types.Typ[types.Rune]
		}
		return t, nil
	case *types.Signature:
		yield, ok := operandUnderlying(shape.Params().At(0).Type()).(*types.Signature)
		if !ok {
			return nil, nil
		}
		params := yield.Params()
		switch params.Len() {
		case 1:
			return params.At(0).Type(), nil
		case 2:
			return params.At(0).Type(), params.At(1).Type()
		}
	}
	return nil, nil
}

func operandUnderlying(t types.Type) types.Type {
	if parameter, ok := types.Unalias(t).(*types.TypeParam); ok {
		terms, err := typeparams.NormalTerms(parameter)
		if err != nil || len(terms) == 0 {
			return nil
		}
		// The type checker requires a common shape for these operations.
		return terms[0].Type().Underlying()
	}
	return t.Underlying()
}

func arrayPointerLength(t types.Type) int64 {
	if parameter, ok := types.Unalias(t).(*types.TypeParam); ok {
		var length int64
		if terms, err := typeparams.NormalTerms(parameter); err == nil {
			for _, term := range terms {
				length = max(length, arrayPointerLength(term.Type()))
			}
		}
		return length
	}
	if pointer, ok := t.Underlying().(*types.Pointer); ok {
		if array, ok := pointer.Elem().Underlying().(*types.Array); ok {
			return array.Len()
		}
	}
	return 0
}

// An exact constraint retains the concrete operand's domain identity.
func exactOperandType(t types.Type) types.Type {
	if parameter, ok := types.Unalias(t).(*types.TypeParam); ok {
		if terms, err := typeparams.NormalTerms(parameter); err == nil && len(terms) == 1 && !terms[0].Tilde() {
			return terms[0].Type()
		}
	}
	return t
}
