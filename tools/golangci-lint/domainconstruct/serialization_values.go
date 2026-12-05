package domainconstruct

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/analysis/passes/buildssa"
	"golang.org/x/tools/go/ssa"
)

type boxedObservation struct {
	value ssa.Value
	point flowPoint
}

type boxedVisit struct {
	observation boxedObservation
	path        string
	use         valueUse
	assertion   *payloadAssertion
}

type payloadAssertion struct {
	typ   *types.Interface
	outer *payloadAssertion
}

type boxedWalk struct {
	storage *zeroChecker
	active  map[boxedObservation]bool
	seen    map[boxedVisit]bool
}

// Source types cover generic parameters and return payloads. Local SSA retains
// concrete values boxed into any, including variadic calls, without tracing
// arbitrary byte buffers or performing whole-program pointer analysis.
func (c *serializationChecker) checkBoxedCalls() {
	input := c.pass.ResultOf[buildssa.Analyzer].(*buildssa.SSA)
	// Package-level initializer expressions and their closures are absent
	// from SrcFuncs, which already includes user-declared init functions.
	functions := []*ssa.Function{input.Pkg.Func("init")}
	for index := 0; index < len(functions); index++ {
		functions = append(functions, functions[index].AnonFuncs...)
	}
	functions = append(functions, input.SrcFuncs...)
	storage := &zeroChecker{
		pass: c.pass, policies: c.policies, contracts: c.contracts,
		contexts: make(map[*ssa.BasicBlock]flowContext), locating: make(map[ssa.Value]bool), work: new(workBudget),
	}
	storage.indexStores(functions, true)
	for _, function := range functions {
		for _, block := range function.Blocks {
			for instructionIndex, instruction := range block.Instrs {
				call, ok := instruction.(ssa.CallInstruction)
				if !ok {
					continue
				}
				node := c.calls[call.Common().Pos()]
				if node == nil {
					continue
				}
				object := callObject(call.Common())
				c.callPosition = node.Lparen
				for _, boundary := range c.contracts.boundariesFor(object, c.policies) {
					for _, index := range boundary.Results {
						if index < call.Common().Signature().Results().Len() {
							c.checkType(newEncodingOperand(node, boundary, "result"), call.Common().Signature().Results().At(index).Type())
						}
					}
					if callee := call.Common().StaticCallee(); callee != nil {
						arguments := callee.TypeArgs()
						for _, index := range boundary.TypeParameters {
							if index < len(arguments) {
								c.checkType(newEncodingOperand(node, boundary, "type-argument"), arguments[index])
							}
						}
					}
					for _, selection := range []struct {
						indices   []int
						operation string
					}{{boundary.Encode, "encode"}, {boundary.Decode, "decode"}} {
						for _, index := range selection.indices {
							arguments := c.arguments(node, object, index)
							var source ast.Node = node
							if len(arguments) != 0 {
								source = arguments[0]
							}
							operand := newEncodingOperand(source, boundary, selection.operation)
							argument := contractArgument(call.Common(), index)
							if index == -1 && argument != nil && !call.Common().IsInvoke() && !exactMethodReceiver(call.Common(), argument) {
								c.checkType(operand, object.Type().(*types.Signature).Recv().Type())
								continue
							}
							storage.resetWork()
							walk := boxedWalk{storage: storage, active: make(map[boxedObservation]bool), seen: make(map[boxedVisit]bool)}
							c.checkBoxedValue(argument, operand, flowPoint{block, instructionIndex}, &walk)
						}
					}
				}
			}
		}
	}
	c.callPosition = token.NoPos
}

func (c *serializationChecker) checkBoxedValue(value ssa.Value, operand encodingOperand, point flowPoint, walk *boxedWalk) {
	if value == nil {
		return
	}
	t := value.Type()
	if operand.assertion != nil && !interfaceValueType(t) {
		for assertion := operand.assertion; assertion != nil; assertion = assertion.outer {
			if !types.Implements(t, assertion.typ) {
				return
			}
		}
		operand.assertion = nil
	}
	if operand.defaultSQLScan {
		// Native Scan replaces the payload at a pointer to an empty interface.
		if pointer, ok := t.Underlying().(*types.Pointer); ok {
			if destination, ok := pointer.Elem().Underlying().(*types.Interface); ok && destination.Empty() {
				return
			}
		}
	}
	observation := boxedObservation{value, point}
	visit := boxedVisit{observation, operand.path, operand.use, operand.assertion}
	storage := walk.storage
	if walk.seen[visit] || walk.active[observation] || !storage.work.take() {
		return
	}
	// Reuse work on the same path. While visiting a value, stop cycles even
	// when following a recursive field would extend the displayed path.
	walk.seen[visit] = true
	walk.active[observation] = true
	defer delete(walk.active, observation)
	operand = operand.forType(t)
	c.checkType(operand, t)
	if c.policies.lookup(t) != nil {
		return // The declared root owns its entire encoded representation.
	}
	switch value := value.(type) {
	case *ssa.MakeInterface:
		if operand.defaultJSONDecode {
			if _, pointer := value.X.Type().Underlying().(*types.Pointer); !pointer {
				return // Default decoding replaces a non-pointer interface payload.
			}
			if literal, ok := value.X.(*ssa.Const); ok && literal.IsNil() {
				return // Default decoding also replaces a boxed nil pointer.
			}
		}
		if operand.use.json() {
			operand.use = jsonFields // The dynamic value inside an interface is unaddressable.
		}
		c.checkBoxedValue(value.X, operand, point, walk)
		return
	case *ssa.ChangeType:
		if interfaceValueType(value.X.Type()) && interfaceValueType(value.Type()) {
			c.checkBoxedValue(value.X, operand, point, walk)
			return
		}
	case *ssa.ChangeInterface:
		c.checkBoxedValue(value.X, operand, point, walk)
		return
	case *ssa.TypeAssert:
		c.checkBoxedAssertion(value, operand, point, walk)
	case *ssa.Extract:
		if assertion, ok := value.Tuple.(*ssa.TypeAssert); ok && value.Index == 0 {
			c.checkBoxedAssertion(assertion, operand, point, walk)
		}
	case *ssa.Phi:
		for index, edge := range value.Edges {
			if operand.operation != "encode" || storage.referenceEdgeFeasible(point.block, value.Block(), index) {
				c.checkBoxedValue(edge, operand, point, walk)
			}
		}
		return
	case *ssa.Field:
		c.checkBoxedProjection(value.X, []int{value.Field}, operand, point, walk)
		return
	case *ssa.Index:
		if index, known := integerValue(value.Index); known {
			c.checkBoxedProjection(value.X, []int{int(index)}, operand, point, walk)
		}
		return
	case *ssa.UnOp:
		if value.Op == token.MUL {
			if location, known := storage.collectionAddress(value.X); known {
				c.checkBoxedStorage(location, value.Type(), operand, instructionPoint(value), point, walk)
			}
		}
		return
	}
	if pointer, ok := t.Underlying().(*types.Pointer); ok {
		if location, known := storage.collectionAddress(value); known {
			c.checkBoxedStorage(location, pointer.Elem(), operand, point, point, walk)
		}
		return
	}
	if view, known := storage.collectionOf(value); known {
		c.checkBoxedCollection(view, operand, point, point, walk)
	}
}

func (c *serializationChecker) checkBoxedAssertion(assertion *ssa.TypeAssert, operand encodingOperand, point flowPoint, walk *boxedWalk) {
	if !interfaceValueType(assertion.AssertedType) {
		return
	}
	// The interface at a merge need not implement the asserted interface.
	// Apply the assertion when the walk reaches a concrete candidate.
	operand.assertion = &payloadAssertion{assertion.AssertedType.Underlying().(*types.Interface), operand.assertion}
	c.checkBoxedValue(assertion.X, operand, point, walk)
}

func (c *serializationChecker) checkBoxedProjection(value ssa.Value, path []int, operand encodingOperand, point flowPoint, walk *boxedWalk) {
	seen := make(map[valueVisit]bool)
	if operand.operation != "encode" {
		c.checkBoxedValue(walk.storage.projectedReference(value, path, seen, nil), operand, point, walk)
		return
	}
	search := c.boxedReferenceSearch(operand, point, walk)
	for candidate := range walk.storage.projectedReferences(value, path, seen, search).origins {
		c.checkBoxedValue(candidate, operand, point, walk)
	}
}

func (c *serializationChecker) boxedReferenceSearch(operand encodingOperand, point flowPoint, walk *boxedWalk) *referenceSearch {
	return &referenceSearch{
		active: make(map[memoryVisit]bool), collectAlternatives: true, observation: point.block,
		visitOrigin: func(value ssa.Value) {
			// A directly boxed scalar has a known type. Check it while it is
			// visible, even if the retained list of reference origins is full.
			if box, ok := value.(*ssa.MakeInterface); ok {
				if _, scalar := box.X.Type().Underlying().(*types.Basic); scalar {
					c.checkBoxedValue(box, operand, point, walk)
				}
			}
		},
	}
}

func (c *serializationChecker) checkBoxedCollection(view collectionView, operand encodingOperand, point, use flowPoint, walk *boxedWalk) {
	if view.size() == 0 {
		return
	}
	end := view.possibleEnd()
	storage := walk.storage
	visited := make(map[int]bool)
	for _, write := range storage.stores[view.storage.root] {
		if !storage.work.take() {
			return
		}
		if !pathPrefix(write.target.path, view.storage.path) || len(write.target.path) <= len(view.storage.path) {
			continue
		}
		index := write.target.path[len(view.storage.path)]
		if visited[index] || int64(index) < view.start || end >= 0 && int64(index) >= end {
			continue
		}
		visited[index] = true
		child := address{root: view.storage.root, path: append(slices.Clone(view.storage.path), index)}
		c.checkBoxedStorage(child, view.element, operand, point, use, walk)
	}
}

func (c *serializationChecker) checkBoxedStorage(location address, t types.Type, operand encodingOperand, point, use flowPoint, walk *boxedWalk) {
	storage := walk.storage
	if c.policies.lookup(t) != nil || standardPlainType(t) || !storage.work.take() || storage.work.exhausted() {
		return
	}
	operand = operand.forType(t)
	switch shape := t.Underlying().(type) {
	case *types.Struct:
		for selected := range c.jsonShape.fields(t, operand.use.json()) {
			if storage.work.exhausted() {
				return
			}
			if child, read, known := storage.fieldStorage(location, shape, selected, point, use); known {
				field := operand
				field.path = fieldPath(operand.path, selected.path)
				field.use = operand.use.forField(selected)
				c.checkBoxedStorage(child, selected.field.Type(), field, read, use, walk)
			}
		}
	case *types.Array:
		view := collectionView{storage: location, element: shape.Elem(), end: shape.Len(), capacity: exactCapacity(shape.Len())}
		c.checkBoxedCollection(view, operand, point, use, walk)
	default:
		if operand.operation == "encode" && localStorageRoot(location.root) {
			for value := range storage.referenceOrigin(location, point, c.boxedReferenceSearch(operand, use, walk)).origins {
				c.checkBoxedValue(value, operand, use, walk)
			}
		} else if value := storage.exactStoredReference(location, point); value != nil {
			c.checkBoxedValue(value, operand, use, walk)
		}
	}
}
