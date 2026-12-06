// Package domainconstruct checks construction and zero-value use of domain values.
package domainconstruct

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// Analyzer requires approved construction for annotated domain types.
var Analyzer = &analysis.Analyzer{
	Name:       "domainconstruct",
	Doc:        "require constructors for annotated domain values",
	Run:        run,
	FactTypes:  []analysis.Fact{new(constructionFact)},
	ResultType: reflect.TypeFor[policySet](),
	Requires:   []*analysis.Analyzer{contractsAnalyzer},
}

type checker struct {
	pass           *analysis.Pass
	policies       policySet
	contracts      *contractSet
	storageAliases map[*types.Var]storageBinding
	loopEdges      *loopStorageEdges
	choiceEdges    *choiceStorageEdges
	closureDefs    map[*types.Var]*ast.FuncLit
	functionUses   map[*types.Var]int
	directCalls    map[*types.Var]*ast.CallExpr
}

func run(pass *analysis.Pass) (any, error) {
	c := &checker{pass: pass, policies: make(policySet), contracts: pass.ResultOf[contractsAnalyzer].(*contractSet)}
	c.collectPolicies()
	for _, imported := range pass.AllObjectFacts() {
		object, typeName := imported.Object.(*types.TypeName)
		fact, construction := imported.Fact.(*constructionFact)
		if typeName && construction && c.policies[object] == nil {
			c.policies[object] = &policy{name: object.Pkg().Name() + "." + object.Name(), typ: object.Type(), fact: fact}
		}
	}
	if len(c.policies) == 0 {
		return c.policies, nil
	}
	for _, file := range pass.Files {
		c.walk(file, nil)
	}
	return c.policies, nil
}

func (c *checker) walk(root ast.Node, ancestors []ast.Node) {
	ast.Inspect(root, func(node ast.Node) bool {
		if node == nil {
			finished := ancestors[len(ancestors)-1]
			ancestors = ancestors[:len(ancestors)-1]
			if call, ok := finished.(*ast.CallExpr); ok {
				c.finishSliceCall(call, ancestors)
			}
			return true
		}
		if !c.check(node, ancestors) {
			return false
		}
		if comparison, ok := node.(*ast.BinaryExpr); ok && (comparison.Op == token.LAND || comparison.Op == token.LOR) {
			c.walkShortCircuit(comparison, append(ancestors, comparison))
			return false
		}
		ancestors = append(ancestors, node)
		return true
	})
}

func (c *checker) check(node ast.Node, ancestors []ast.Node) bool {
	switch node := node.(type) {
	case *ast.BlockStmt, *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
		c.walkStorageStatement(node.(ast.Stmt), ancestors)
		return false
	case *ast.FuncLit:
		if c.closureCheckedAtInvocation(node, ancestors) {
			return false
		}
		if len(c.storageAliases) != 0 {
			c.checkClosure(node, ancestors)
			return false
		}
	case *ast.CallExpr:
		if c.pass.TypesInfo.Types[node.Fun].IsType() {
			return c.checkConversion(node, ancestors)
		}
		if c.sliceWriteBuiltin(node) != "" {
			return true // Check the write after evaluating the operands.
		}
		c.checkCallTransfers(node, ancestors)
		c.checkGenericConstruction(node, ancestors)
		if variable, ok := expressionObject(c.pass.TypesInfo, node.Fun).(*types.Var); ok {
			if literal := c.closureDefs[variable]; literal != nil && c.directClosureCall(variable) == node {
				c.checkClosure(literal, ancestors)
			}
		}
	case *ast.CompositeLit:
		if p := c.policy(c.pass.TypesInfo.TypeOf(node)); p != nil &&
			!c.approved(p, ancestors) && !zeroCompositeContents(c.pass.TypesInfo, node) {
			c.reportConstruction(node, p)
			return false
		}
		c.checkLiteralTransfers(node, ancestors)
	case *ast.ValueSpec:
		if len(node.Names) == len(node.Values) {
			for index, name := range node.Names {
				c.checkStoreExposure(name, node.Values[index], ancestors)
			}
		}
		c.checkTransfers(node.Values, len(node.Names), func(index int) types.Type {
			return c.pass.TypesInfo.Defs[node.Names[index]].Type()
		}, ancestors)
	case *ast.ReturnStmt:
		c.checkReturn(node, ancestors)
	case *ast.AssignStmt:
		for index, target := range node.Lhs {
			if !c.checkAssignment(target, ancestors) {
				return false
			}
			if len(node.Lhs) == len(node.Rhs) {
				c.checkStoreExposure(target, node.Rhs[index], ancestors)
			}
			if node.Tok != token.ASSIGN && node.Tok != token.DEFINE {
				if p := c.policy(c.pass.TypesInfo.TypeOf(target)); p != nil && !c.approved(p, ancestors) {
					c.reportConstruction(node, p)
					return false
				}
			}
		}
		c.checkTransfers(node.Rhs, len(node.Lhs), func(index int) types.Type {
			return c.pass.TypesInfo.TypeOf(node.Lhs[index])
		}, ancestors)
	case *ast.IncDecStmt:
		if !c.checkWrite(node.X, ancestors, false) {
			return false
		}
		if p := c.policy(c.pass.TypesInfo.TypeOf(node.X)); p != nil && !c.approved(p, ancestors) {
			c.reportConstruction(node, p)
			return false
		}
	case *ast.SendStmt:
		c.checkSend(node, ancestors)
	case *ast.SelectorExpr:
		if implicitlyAddressedVariable(c.pass.TypesInfo, node) != nil && !c.checkAddressExposure(node, node.X, ancestors) {
			return false
		}
	case *ast.UnaryExpr:
		if node.Op == token.AND && !c.checkAddressExposure(node, node.X, ancestors) {
			return false
		}
	case *ast.SliceExpr:
		t := exactOperandType(c.pass.TypesInfo.TypeOf(node.X))
		if pointer, ok := t.Underlying().(*types.Pointer); ok {
			t = pointer.Elem()
		}
		if array, ok := t.Underlying().(*types.Array); ok && !c.emptyCapacity(node) && !c.observedSlice(node, array.Elem(), ancestors) {
			p := ownership{policy: c.policy(t)}
			if p.policy == nil || c.approved(p.policy, ancestors) {
				p = c.storageAccessOwner(node.X, node.X, ancestors)
			}
			if p.policy != nil {
				c.reportOwnership(node, p, "domainconstruct.mutable-exposure", "slice", "mutable-contents",
					fmt.Sprintf("do not expose mutable contents of %s", p.name))
				return false
			}
		}
	}

	expr, ok := node.(ast.Expr)
	if !ok {
		return true
	}
	p := c.policy(c.pass.TypesInfo.TypeOf(expr))
	if p == nil || c.approved(p, ancestors) {
		return true
	}
	if c.pass.TypesInfo.Types[expr].Value != nil && !c.constantCopy(expr) {
		if c.constantObservation(expr, ancestors) {
			return true
		}
		if !isZeroExpression(c.pass.TypesInfo, expr) {
			c.reportConstruction(expr, p)
			return false
		}
		return true
	}
	switch expr := expr.(type) {
	case *ast.BinaryExpr:
		c.reportConstruction(expr, p)
		return false
	case *ast.UnaryExpr:
		if expr.Op == token.ADD || expr.Op == token.SUB || expr.Op == token.XOR || expr.Op == token.NOT {
			c.reportConstruction(expr, p)
			return false
		}
	}
	return true
}

func (c *checker) checkConversion(call *ast.CallExpr, ancestors []ast.Node) bool {
	if len(call.Args) != 1 {
		return true
	}
	target := exactOperandType(c.pass.TypesInfo.TypeOf(call))
	source := exactOperandType(c.pass.TypesInfo.TypeOf(call.Args[0]))
	if types.Identical(target, source) {
		return true
	}
	if _, pointer := source.Underlying().(*types.Pointer); pointer && types.Identical(source.Underlying(), target.Underlying()) {
		return true // The pointer conversion keeps the pointee's domain type.
	}
	if _, pointer := types.Unalias(target).(*types.Pointer); pointer && c.pass.TypesInfo.Types[call.Args[0]].IsNil() {
		return true
	}
	if p := c.policy(target); p != nil && !c.approved(p, ancestors) &&
		!c.isZeroConversion(call, target) {
		c.reportConstruction(call, p)
		return false
	}
	var owner ownership
	// A shallow struct conversion can drop the source's domain identity and
	// retain its mutable fields. Checking that case requires following those
	// fields through the conversion.
	if _, pointer := types.Unalias(source).(*types.Pointer); pointer && !interfaceValueType(target) {
		if p := c.policy(source); p != nil && !c.approved(p, ancestors) {
			owner = ownership{policy: p}
		}
	}
	if _, slice := operandUnderlying(source).(*types.Slice); slice {
		prefix := arrayPointerLength(target)
		if array, ok := target.Underlying().(*types.Array); ok && referenceBearingValue(array.Elem()) {
			prefix = array.Len()
		}
		if prefix > 0 {
			if candidate := c.sliceElementsOwner(call.Args[0], prefix, false, ancestors); candidate.policy != nil {
				owner = candidate
			}
		}
	}
	if owner.policy != nil {
		c.reportOwnership(call, owner, "domainconstruct.mutable-exposure", "conversion", "mutable-representation",
			fmt.Sprintf("do not expose mutable representation of %s", owner.name))
		return false
	}
	return true
}

func (c *checker) checkAssignment(target ast.Expr, ancestors []ast.Node) bool {
	switch target := ast.Unparen(target).(type) {
	case *ast.Ident:
		return true
	case *ast.StarExpr:
		if binding := c.descriptorBinding(target.X); binding.descriptors != nil &&
			(binding.owner.policy == nil || c.approved(binding.owner.policy, ancestors)) {
			return true // This rebinds the local descriptor.
		}
	}
	return c.checkWrite(target, ancestors, false)
}

func (c *checker) checkWrite(target ast.Expr, ancestors []ast.Node, referenceOperand bool) bool {
	addressTarget := target
	if referenceOperand {
		// A repacked slice's slots are local even when its elements point
		// into protected storage.
		for base := target; ; {
			if slice, owner := c.repackedSource(base, ancestors); slice != nil && (owner.policy == nil || c.approved(owner.policy, ancestors)) {
				return true
			}
			view, ok := c.withoutStorageWrappers(base).(*ast.SliceExpr)
			if !ok {
				break
			}
			base = view.X
		}
		// A builtin follows the destination reference. A view over an array
		// copy still writes the copy's local slots.
		addressTarget = nil
		if view, ok := c.withoutStorageWrappers(target).(*ast.SliceExpr); ok {
			addressTarget = view
		}
	}
	if p := c.storageAccessOwner(target, addressTarget, ancestors); p.policy != nil {
		c.reportOwnership(target, p, "domainconstruct.field-write", "assignment", "protected-field",
			fmt.Sprintf("modify %s through %s", p.name, strings.Join(p.fact.Constructors, " or ")))
		return false
	}
	if index, ok := ast.Unparen(target).(*ast.IndexExpr); ok {
		info := c.pass.TypesInfo
		if mapping, ok := operandUnderlying(info.TypeOf(index.X)).(*types.Map); ok {
			c.checkTransfer(index.Index, info.TypeOf(index.Index), mapping.Key(), ancestors)
		}
	}
	return true
}

func (c *checker) checkAddressExposure(expression, target ast.Expr, ancestors []ast.Node) bool {
	// A local descriptor's address retains its binding. Check the owner at
	// dereference or at the operation that transfers the pointer.
	if address, ok := expression.(*ast.UnaryExpr); ok && address.Op == token.AND && c.descriptorVariable(target) != nil {
		return true
	}
	p := c.storageAccessOwner(target, target, ancestors)
	if p.policy == nil {
		return true
	}
	c.reportOwnership(expression, p, "domainconstruct.mutable-exposure", "address", "mutable-contents",
		fmt.Sprintf("do not expose mutable contents of %s", p.name))
	return false
}

func (c *checker) unapprovedOwner(expr ast.Expr, ancestors []ast.Node) ownership {
	return c.storageAccessOwner(expr, nil, ancestors)
}

// An address operation reaches the copy's owner only across a reference from
// that copy. Reading or handing off the reference itself also retains its owner.
func (c *checker) storageAccessOwner(expr, addressTarget ast.Expr, ancestors []ast.Node) ownership {
	return c.expressionStorageOwner(expr, addressTarget, nil, ancestors)
}

func (c *checker) expressionStorageOwner(expr, addressTarget, member ast.Expr, ancestors []ast.Node) ownership {
	switch expr := ast.Unparen(expr).(type) {
	case *ast.Ident:
		if len(c.storageAliases) != 0 {
			variable, _ := c.pass.TypesInfo.Uses[expr].(*types.Var)
			binding := c.storageAliases[variable]
			if binding.copied == nil {
				return c.bindingOwner(binding, ancestors)
			}
			if addressTarget == nil || storeUsesReference(c.pass.TypesInfo, addressTarget) {
				switch member := member.(type) {
				case *ast.SelectorExpr:
					index := c.pass.TypesInfo.Selections[member].Index()[0]
					return c.bindingOwner(binding.copied.member(int64(index)), ancestors)
				case *ast.IndexExpr:
					if index, fixed := c.fixedStorageIndex(member); fixed {
						return c.bindingOwner(binding.copied.member(index), ancestors)
					}
					owner := c.copiedStorageOwner(binding.copied, ancestors)
					owner.possible = owner.policy != nil
					return owner
				default:
					return c.copiedStorageOwner(binding.copied, ancestors)
				}
			}
		}
	case *ast.CallExpr:
		if source := c.storageConversionSource(expr); source != nil {
			if _, shallow := c.pass.TypesInfo.TypeOf(expr).Underlying().(*types.Struct); shallow {
				if owner := c.policy(c.pass.TypesInfo.TypeOf(source)); owner != nil && !c.approved(owner, ancestors) {
					return ownership{policy: owner}
				}
			}
			return c.expressionStorageOwner(source, addressTarget, member, ancestors)
		}
		if source := c.emptySpreadAppendSource(expr); source != nil {
			return c.expressionStorageOwner(c.mutableStorageBase(source), addressTarget, member, ancestors)
		}
	case *ast.TypeAssertExpr:
		base := c.assertedStorageBase(expr)
		if base == nil && expr.Type != nil && containsMutableStorage(c.pass.TypesInfo.TypeOf(expr.Type), make(map[types.Type]bool)) &&
			(addressTarget == nil || storeUsesReference(c.pass.TypesInfo, addressTarget)) {
			base = c.boxedStorageBase(expr.X)
		}
		return c.expressionStorageOwner(base, addressTarget, member, ancestors)
	case *ast.SelectorExpr:
		if selection := c.pass.TypesInfo.Selections[expr]; selection != nil && selection.Kind() == types.FieldVal {
			owner := selection.Recv()
			for _, index := range selection.Index() {
				if pointer, ok := owner.Underlying().(*types.Pointer); ok {
					owner = pointer.Elem()
				}
				if p := c.policy(owner); p != nil && !c.approved(p, ancestors) {
					return ownership{policy: p}
				}
				owner = owner.Underlying().(*types.Struct).Field(index).Type()
			}
			if binding, found := c.projectedCopiedMember(expr); found {
				if addressTarget != nil && !storeUsesReference(c.pass.TypesInfo, addressTarget) {
					return ownership{}
				}
				return c.bindingOwner(binding, ancestors)
			}
			return c.expressionStorageOwner(expr.X, addressTarget, expr, ancestors)
		}
	case *ast.IndexExpr:
		t := c.pass.TypesInfo.TypeOf(expr.X)
		if pointer, ok := operandUnderlying(t).(*types.Pointer); ok {
			t = pointer.Elem() // Indexing a pointer to an array implicitly dereferences it.
		}
		if p := c.policy(t); p != nil && !c.approved(p, ancestors) {
			return ownership{policy: p}
		}
		if slice, owner := c.repackedSource(expr.X, ancestors); slice != nil {
			if owner.policy != nil && !c.approved(owner.policy, ancestors) {
				return owner
			}
			if addressTarget != nil && !storeUsesReferenceBelow(c.pass.TypesInfo, addressTarget, expr) {
				return ownership{} // Replacing an outer slot leaves the pointee alone.
			}
			return c.repackedAccessOwner(slice, expr, ancestors)
		}
		if binding, found := c.projectedCopiedMember(expr); found {
			if addressTarget != nil && !storeUsesReference(c.pass.TypesInfo, addressTarget) {
				return ownership{}
			}
			return c.bindingOwner(binding, ancestors)
		}
		return c.expressionStorageOwner(expr.X, addressTarget, expr, ancestors)
	case *ast.StarExpr:
		return c.expressionStorageOwner(expr.X, addressTarget, member, ancestors)
	case *ast.SliceExpr:
		if slice, owner := c.repackedSource(expr, ancestors); slice != nil {
			if owner.policy != nil && !c.approved(owner.policy, ancestors) {
				return owner
			}
			return c.repackedAccessOwner(slice, nil, ancestors)
		}
		return c.expressionStorageOwner(expr.X, addressTarget, nil, ancestors)
	}
	return ownership{}
}

func (c *checker) approved(p *policy, ancestors []ast.Node) bool {
	if p.functions == nil {
		return false
	}
	for _, ancestor := range slices.Backward(ancestors) {
		switch function := ancestor.(type) {
		case *ast.FuncLit:
			// Construction permission belongs to the declared function body.
			// Closures can execute outside that body's validation path.
			return false
		case *ast.FuncDecl:
			fn, _ := c.pass.TypesInfo.Defs[function.Name].(*types.Func)
			return p.functions[fn]
		}
	}
	return false
}

func (c *checker) constantCopy(expr ast.Expr) bool {
	constant, ok := expressionObject(c.pass.TypesInfo, expr).(*types.Const)
	return ok && types.Identical(constant.Type(), c.pass.TypesInfo.TypeOf(expr))
}

// Comparisons and range bounds can give constants a contextual type. Range
// bindings are checked separately, at the point where iteration creates values.
// An explicit conversion still requests construction and is checked first.
func (c *checker) constantObservation(expr ast.Expr, ancestors []ast.Node) bool {
	if _, conversion := ast.Unparen(expr).(*ast.CallExpr); conversion {
		return false
	}
	for _, ancestor := range slices.Backward(ancestors) {
		switch parent := ancestor.(type) {
		case *ast.ParenExpr:
			continue
		case *ast.BinaryExpr:
			switch parent.Op {
			case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
				return true
			}
			if c.pass.TypesInfo.Types[parent].Value != nil {
				expr = parent
				continue
			}
		case *ast.UnaryExpr:
			if c.pass.TypesInfo.Types[parent].Value != nil {
				expr = parent
				continue
			}
		case *ast.RangeStmt:
			return ast.Unparen(parent.X) == ast.Unparen(expr)
		case *ast.CaseClause:
			for _, item := range parent.List {
				if ast.Unparen(item) == ast.Unparen(expr) {
					return true
				}
			}
		}
		break
	}
	return false
}

func isZeroExpression(info *types.Info, expr ast.Expr) bool {
	expr = ast.Unparen(expr)
	if literal, ok := expr.(*ast.CompositeLit); ok {
		_, address := info.TypeOf(literal).Underlying().(*types.Pointer)
		return !address && zeroCompositeContents(info, literal)
	}
	value := info.Types[expr]
	return value.IsNil() || constantZero(value.Value)
}

func (c *checker) isZeroConversion(call *ast.CallExpr, target types.Type) bool {
	if isZeroExpression(c.pass.TypesInfo, call) {
		return true
	}
	if _, generic := types.Unalias(c.pass.TypesInfo.TypeOf(call)).(*types.TypeParam); !generic {
		return false
	}
	// Conversions to an exact type parameter have no constant result in
	// go/types. A zero integer converted to string still produces one rune.
	scalar, ok := target.Underlying().(*types.Basic)
	value := c.pass.TypesInfo.Types[call.Args[0]].Value
	return ok && constantZero(value) && (scalar.Kind() != types.String || value.Kind() == constant.String)
}

func zeroCompositeContents(info *types.Info, literal *ast.CompositeLit) bool {
	shape := compositeShape(info.TypeOf(literal))
	switch shape.(type) {
	case *types.Array, *types.Struct:
		for index, element := range literal.Elts {
			value := element
			if pair, keyed := element.(*ast.KeyValueExpr); keyed {
				value = pair.Value
			}
			if !isZeroExpression(info, value) || boxedByConversion(info.TypeOf(value), literalElementType(info, shape, element, index)) {
				return false
			}
		}
		return true
	}
	return false
}

func (c *checker) reportConstruction(node ast.Node, p *policy) {
	c.reportProtected(node, p, "domainconstruct.constructor-bypass", "construction", "constructor-required",
		fmt.Sprintf("construct %s through %s", p.name, strings.Join(p.fact.Constructors, " or ")))
}
