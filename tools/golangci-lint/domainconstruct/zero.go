package domainconstruct

import (
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/buildssa"
	"golang.org/x/tools/go/ssa"

	"github.com/stolostron/ocm-fleet/tools/golangci-lint/diagnostic"
)

// ZeroAnalyzer checks whether invalid zero values reach domain operations.
var ZeroAnalyzer = &analysis.Analyzer{
	Name:     "domainzero",
	Doc:      "report invalid zero domain values at their uses",
	Run:      runZero,
	Requires: []*analysis.Analyzer{Analyzer, contractsAnalyzer, buildssa.Analyzer},
}

type zeroChecker struct {
	pass                 *analysis.Pass
	policies             policySet
	contracts            *contractSet
	contexts             map[*ssa.BasicBlock]flowContext
	equalities           map[*ssa.Function][]*ssa.BinOp
	errorMerges          map[*ssa.Function][]*ssa.Phi
	mutations            map[mutationQuery]mutationKind
	reads                map[ssa.Value]storageRead
	incomingSlices       map[incomingSliceField]ssa.Value
	stores               map[ssa.Value][]storageWrite
	publications         map[ssa.Value][]slotPublication
	globalIndirectWrites map[*ssa.Function][]globalIndirectWrite
	collectionWrites     map[ssa.Value][]mutationTarget
	zeroStorage          map[valueVisit]bool
	zeroTypes            map[zeroTypeVisit]*zeroProblem
	jsonShape            jsonFieldCache
	reported             map[zeroReport]bool
	interesting          map[types.Type]bool
	locating             map[ssa.Value]bool
	returns              map[token.Pos]bool
	comparisons          map[token.Pos]bool
	expressions          map[token.Pos]sourceExpression
	deferred             map[*ssa.Function][]*ssa.Defer
	work                 *workBudget
}

type zeroTypeVisit struct {
	typ types.Type
	use valueUse
}

type zeroProblem struct {
	name       string
	typ        types.Type
	value      string
	path       string
	reason     zeroReason // Zero source or missing validity contract, independent of certainty.
	possible   bool
	provenance []zeroStep
}

type zeroStep struct {
	kind   string
	pos    token.Pos
	detail string
}

// Alternatives share one certainty rule across SSA values, storage, collections,
// and generic summaries: zero on only some feasible paths is a possible zero.
type zeroAlternatives struct {
	first        *zeroProblem
	paths        int
	zeros        int
	possible     bool
	mixedReasons bool
}

// add reports whether further paths cannot change the selected problem or its
// certainty. Once a zero is possible, later paths cannot make it definite or
// replace the first problem's provenance.
func (alternatives *zeroAlternatives) add(problem *zeroProblem) bool {
	alternatives.paths++
	if problem == nil {
		return alternatives.first != nil
	}
	alternatives.zeros++
	if alternatives.first == nil {
		alternatives.first = problem
	} else if alternatives.first.reason != problem.reason {
		alternatives.mixedReasons = true
	}
	alternatives.possible = alternatives.possible || problem.possible ||
		problem.name != alternatives.first.name || problem.path != alternatives.first.path
	return alternatives.possible || alternatives.zeros != alternatives.paths
}

func (alternatives zeroAlternatives) problem() *zeroProblem {
	if alternatives.possible || alternatives.zeros != alternatives.paths {
		return alternatives.first.uncertain()
	}
	if alternatives.mixedReasons && alternatives.first.reason != reasonMergedZero {
		merged := *alternatives.first
		merged.reason = reasonMergedZero
		for index, step := range merged.provenance {
			if step.kind == "source" {
				merged.provenance = slices.Clone(merged.provenance)
				merged.provenance[index].detail = "on one incoming path, " + step.detail
				break
			}
		}
		return &merged
	}
	return alternatives.first
}

type zeroReport struct {
	pos       token.Pos
	typ       types.Type
	path      string
	operation string
	argument  int
}

type flowPoint struct {
	block *ssa.BasicBlock
	index int
}

func runZero(pass *analysis.Pass) (any, error) {
	c := &zeroChecker{
		pass:        pass,
		policies:    pass.ResultOf[Analyzer].(policySet),
		contracts:   pass.ResultOf[contractsAnalyzer].(*contractSet),
		contexts:    make(map[*ssa.BasicBlock]flowContext),
		reported:    make(map[zeroReport]bool),
		interesting: make(map[types.Type]bool),
		locating:    make(map[ssa.Value]bool),
		returns:     returnPositions(pass.Files),
		comparisons: make(map[token.Pos]bool),
		expressions: make(map[token.Pos]sourceExpression),
		work:        new(workBudget),
	}
	for _, finding := range c.contracts.presenceDiagnostics {
		pass.Report(finding)
	}
	c.checkZeroComparisons()
	for object, positions := range c.contracts.writes {
		if object.Pkg() != pass.Pkg && c.contracts.sentinels[object] {
			for _, pos := range positions {
				pass.Report((diagnostic.Finding{
					Rule: "domainzero.error-sentinel-write", Certainty: diagnostic.Known,
					Operation: "mutation", Value: object.Name(), Type: typeIdentity(object.Type()),
					Reason: "non-nil-sentinel-required", Pos: pos,
					Message: fmt.Sprintf("do not reassign or expose the address of non-nil error sentinel %s", object.Name()),
				}).Diagnostic())
			}
		}
	}
	for object, p := range c.policies {
		if object.Pkg() == pass.Pkg && p != nil && p.fact.ZeroValid {
			if problem := c.zeroType(object.Type(), "", wholeValue); problem != nil {
				pass.Report((diagnostic.Finding{
					Rule: "domainzero.invalid-zero-policy", Certainty: diagnostic.Known,
					Operation: "declaration", Value: object.Name(), Type: typeIdentity(p.typ), Path: problem.path,
					Reason: "required-field-invalid-zero", Pos: object.Pos(),
					Message: fmt.Sprintf("%s declares a valid zero but required value at path %s has invalid zero %s", p.name, problem.path, problem.name),
				}).Diagnostic())
			}
		}
	}
	flowNeeded := false
	for _, p := range c.policies {
		if p != nil && !p.fact.ZeroValid {
			flowNeeded = true
			break
		}
	}
	if !flowNeeded {
		return nil, nil // Interfaces alone cannot introduce an enrolled domain type.
	}
	input := pass.ResultOf[buildssa.Analyzer].(*buildssa.SSA)
	c.indexStores(input.SrcFuncs, false)
	for _, function := range input.SrcFuncs {
		for _, block := range function.Blocks {
			c.resetWork()
			context := c.contextAt(block)
			if !context.possible {
				continue
			}
			for index, instruction := range block.Instrs {
				point := flowPoint{block, index}
				c.checkInstruction(instruction, point, context)
				if call, ok := instruction.(*ssa.Call); ok && testingExit(&call.Call) {
					c.resetWork()
					c.checkCleanup(point, context)
					break
				}
			}
		}
	}
	return nil, nil
}

func (c *zeroChecker) checkInstruction(instruction ssa.Instruction, point flowPoint, context flowContext) {
	c.resetWork()
	check := func(value ssa.Value, operation string, mode valueUse, argument int) {
		if mode == outputStorage {
			return
		}
		useContext := context
		useContext.use = mode
		if problem := c.operandProblem(value, point, useContext); problem != nil {
			use := zeroUse{pos: instructionPosition(instruction, point), argument: argument}
			if call, ok := instruction.(ssa.CallInstruction); ok {
				use.call = call.Common()
			}
			c.report(use, problem, operation, value)
		}
	}
	switch instruction := instruction.(type) {
	case ssa.CallInstruction:
		c.checkCall(instruction, point, context, false)
	case *ssa.RunDefers:
		c.checkCleanup(point, context)
	case *ssa.Panic:
		if instruction.Pos().IsValid() && !processExitBefore(instruction, point) {
			check(instruction.X, "panic", wholeValue, 0)
			c.resetWork()
			c.checkCleanup(point, context)
		}
	case *ssa.Return:
		c.checkResults(instruction.Results, point, context, instructionPosition(instruction, point))
	case *ssa.MapUpdate:
		check(instruction.Key, "map-key", wholeValue, 0)
		check(instruction.Value, "map-value", wholeValue, 0)
	case *ssa.Send:
		check(instruction.X, "send", wholeValue, 0)
	case *ssa.Select:
		for _, state := range instruction.States {
			if state.Dir == types.SendOnly && c.valueTruth(state.Chan, context, make(map[ssa.Value]bool)) != isZero {
				if problem := c.operandProblem(state.Send, point, context); problem != nil {
					c.report(zeroUse{pos: state.Pos}, problem, "send", state.Send)
				}
			}
		}
	case *ssa.Lookup:
		check(instruction.Index, "map-key", wholeValue, 0)
	case *ssa.BinOp:
		if c.comparisons[instruction.Pos()] {
			return
		}
		for index, operand := range []ssa.Value{instruction.X, instruction.Y} {
			if c.ownRepresentation(operand.Type(), point) {
				// A constructor may inspect its representation before it is valid.
				continue
			}
			// Comparing pointers observes identity or absence, not domain state.
			if _, pointer := operand.Type().Underlying().(*types.Pointer); !pointer {
				check(operand, "operand", wholeValue, index)
			}
		}
	case *ssa.Convert:
		if c.checksConversionOperand(instruction.X.Type(), instruction.Type(), point) {
			check(instruction.X, "conversion", wholeValue, 0)
		}
	case *ssa.ChangeType:
		if interfaceValueType(instruction.Type()) && interfaceValueType(instruction.X.Type()) {
			break // Interface conversion preserves the payload until it is used.
		}
		if !types.Identical(instruction.Type(), instruction.X.Type()) && c.checksConversionOperand(instruction.X.Type(), instruction.Type(), point) {
			check(instruction.X, "conversion", wholeValue, 0)
		}
	case *ssa.Store:
		if c.checkYieldReturn(instruction, point, context) {
			return
		}
		if address, ok := c.collectionAddress(instruction.Addr); ok {
			if !c.freshStorageAt(address.root, context) || c.slotPublishedBefore(address, point) {
				check(instruction.Val, "assignment", wholeValue, 0)
			}
		} else if c.interestingType(instruction.Val.Type()) {
			if c.borrowedSliceElement(instruction.Addr) || c.pointerLoadedFromBorrowedSlot(instruction.Addr) ||
				pointerAssertion(instruction.Addr) != nil {
				check(instruction.Val, "assignment", wholeValue, 0)
			} else if phi, ok := instruction.Addr.(*ssa.Phi); ok {
				for _, incoming := range phi.Edges {
					if address, known := c.collectionAddress(incoming); !known || !c.freshStorageAt(address.root, context) || c.slotPublishedBefore(address, point) {
						check(instruction.Val, "assignment", wholeValue, 0)
						break
					}
				}
			}
		}
	}
}

// SSA inserts a synthetic panic after a call known never to return.
func processExitBefore(panicValue *ssa.Panic, point flowPoint) bool {
	previous := point.index - 1
	if payload, ok := panicValue.X.(*ssa.MakeInterface); ok && previous >= 0 && point.block.Instrs[previous] == payload {
		previous--
	}
	if previous < 0 {
		return false
	}
	call, ok := point.block.Instrs[previous].(*ssa.Call)
	if !ok || call.Pos() != panicValue.Pos() {
		return false
	}
	function := callObject(call.Common())
	return function != nil && function.Pkg() != nil && function.Pkg().Path() == "os" && function.Name() == "Exit"
}

func (c *zeroChecker) checkCall(instruction ssa.CallInstruction, point flowPoint, context flowContext, executingDefer bool) {
	call := instruction.Common()
	if unsafeBuiltin(call) || typeOnlyCall(call) {
		return
	}
	_, deferred := instruction.(*ssa.Defer)
	if (!deferred || executingDefer) && c.checkCollectionBuiltin(instruction, point, context) {
		return
	}
	if deferred && !executingDefer {
		if builtin, ok := call.Value.(*ssa.Builtin); ok && (builtin.Name() == "copy" || builtin.Name() == "clear") {
			return // Copy and clear observe captured backing storage at execution.
		}
	}
	lateWork := workBudget(maxLateOperandWork)
	check := func(value ssa.Value, operation string, index int) {
		use := c.argumentUse(call, index)
		if use == outputStorage || !c.interestingType(value.Type()) {
			return
		}
		if deferred && deferredReference(value) != executingDefer {
			return
		}
		useContext := context
		useContext.use = use
		if problem := c.operandProblemWithReserve(value, point, useContext, &lateWork); problem != nil {
			ref := zeroUse{pos: instructionPosition(instruction, point), call: call, argument: index}
			c.report(ref, problem, operation, value)
		}
	}
	check(call.Value, "receiver", -1)
	for index, argument := range call.Args {
		check(argument, "argument", index)
	}
	if value, ok := instruction.(*ssa.Call); ok {
		c.checkDroppedGuards(value, point)
	}
}

func (c *zeroChecker) checkDroppedGuards(call *ssa.Call, point flowPoint) {
	if fact := c.callContract(&call.Call); fact != nil {
		var reported []resultGuard
		for _, guard := range fact.DroppedGuards {
			if slices.ContainsFunc(reported, func(prior resultGuard) bool {
				return prior.Result == guard.Result && slices.Equal(prior.Path, guard.Path)
			}) {
				continue
			}
			result := call.Call.Signature().Results().At(guard.Result).Type()
			payload, path := guard.project(result)
			if payload == nil {
				continue
			}
			if problem := c.failedResultProblem(payload, guard.Reason, wholeValue, make(map[types.Type]valueUse)); problem != nil {
				problem.path = fieldPath(path, problem.path)
				use := zeroUse{pos: instructionPosition(call, point), argument: guard.Result}
				c.report(use, problem, "call", call)
				reported = append(reported, guard)
			}
		}
	}
}

func (guard resultGuard) project(result types.Type) (types.Type, string) {
	path := ""
	for _, index := range guard.Path {
		field := projectedField(result, index)
		if field == nil {
			return nil, ""
		}
		result = field.Type()
		path = fieldPath(path, field.Name())
	}
	return result, path
}

// Later operands share a small reserve for checks that finish quickly.
func (c *zeroChecker) operandProblemWithReserve(value ssa.Value, point flowPoint, context flowContext, reserve *workBudget) *zeroProblem {
	original := c.work
	if !original.exhausted() {
		if problem := c.operandProblem(value, point, context); problem != nil || !original.exhausted() {
			return problem
		}
		// Retry a boxed literal without spending the later operands' reserve
		// on another traversal of a large aggregate.
		if box, ok := value.(*ssa.MakeInterface); !ok || !scalarZero(box.X) {
			return nil
		}
	}
	c.work = reserve
	problem := c.operandProblem(value, point, context)
	c.work = original
	return problem
}

func (c *zeroChecker) operandProblem(value ssa.Value, point flowPoint, context flowContext) *zeroProblem {
	if !c.work.exhausted() {
		return c.problem(value, nil, value.Type(), point, context, make(map[valueVisit]bool)).withQueryCertainty(c.work, value)
	}
	// A literal needs no storage or path search. Keep this check available
	// when an earlier operand has used the instruction's flow allowance.
	if context.possible && scalarZero(value) {
		return c.zeroType(value.Type(), "", context.use).withValue(c.valueName(value, nil)).
			step("source", value.Pos(), "value is zero on this path")
	}
	return nil
}

func scalarZero(value ssa.Value) bool {
	literal, ok := value.(*ssa.Const)
	if !ok {
		return false
	}
	_, scalar := literal.Type().Underlying().(*types.Basic)
	return scalar && zeroConstant(literal)
}

func (c *zeroChecker) ownRepresentation(t types.Type, point flowPoint) bool {
	p := c.policies.lookup(t)
	function, declared := point.block.Parent().Object().(*types.Func)
	return p != nil && declared && p.functions[function.Origin()]
}

func (c *zeroChecker) checksConversionOperand(source, target types.Type, point flowPoint) bool {
	if unsafePointerConversion(source, target) {
		return false
	}
	_, scalar := target.Underlying().(*types.Basic)
	if scalar && c.policies.lookup(target) == nil && types.Identical(source.Underlying(), target.Underlying()) {
		return !c.ownRepresentation(source, point)
	}
	return true
}

func unsafePointerConversion(source, target types.Type) bool {
	pointer := types.Typ[types.UnsafePointer]
	return collectionOperandShape(target) == pointer || collectionOperandShape(source) == pointer && !interfaceValueType(target)
}

func unsafeBuiltin(call *ssa.CallCommon) bool {
	if builtin, ok := call.Value.(*ssa.Builtin); ok {
		// SSA stores the unqualified name of an unsafe builtin.
		_, unsafe := types.Unsafe.Scope().Lookup(builtin.Name()).(*types.Builtin)
		return unsafe
	}
	return false
}

func typeOnlyCall(call *ssa.CallCommon) bool {
	function := call.StaticCallee()
	return function != nil && function.Pkg != nil && function.Pkg.Pkg.Path() == "reflect" && function.Name() == "TypeOf"
}

func instructionPosition(instruction ssa.Instruction, point flowPoint) token.Pos {
	if pos := instruction.Pos(); pos.IsValid() {
		return pos
	}
	// Implicit operations such as boxing an argument into an interface have
	// no position. Attribute the use to the next operation with source syntax.
	for _, next := range point.block.Instrs[point.index+1:] {
		if pos := next.Pos(); pos.IsValid() {
			return pos
		}
	}
	return instruction.Parent().Pos()
}

func (problem *zeroProblem) source(pos token.Pos, detail string) *zeroProblem {
	if problem == nil || !pos.IsValid() {
		return problem
	}
	for _, step := range problem.provenance {
		if step.kind == "source" {
			return problem
		}
	}
	copy := *problem
	copy.provenance = append([]zeroStep{{"source", pos, detail}}, problem.provenance...)
	return &copy
}

func (problem *zeroProblem) step(kind string, pos token.Pos, detail string) *zeroProblem {
	if problem == nil || !pos.IsValid() {
		return problem
	}
	step := zeroStep{kind, pos, detail}
	for _, existing := range problem.provenance {
		if existing == step {
			return problem
		}
	}
	copy := *problem
	copy.provenance = append(append([]zeroStep(nil), problem.provenance...), step)
	// Keep source context and the most recent transformations without allowing
	// long control-flow paths to produce unbounded diagnostic payloads.
	if len(copy.provenance) > 24 {
		copy.provenance = append(copy.provenance[:12:12], copy.provenance[len(copy.provenance)-12:]...)
	}
	return &copy
}

// uncertain changes confidence at the use without replacing the zero source.
// Branches and unknown effects explain uncertainty through provenance.
func (problem *zeroProblem) uncertain() *zeroProblem {
	if problem == nil {
		return nil
	}
	copy := *problem
	copy.possible = true
	return &copy
}

// Finalize certainty with the allowance used to obtain this evidence.
func (problem *zeroProblem) withQueryCertainty(work *workBudget, value ssa.Value) *zeroProblem {
	if problem != nil && work.exhausted() && (problem.reason != reasonZeroValue || !scalarZero(value)) {
		return problem.uncertain()
	}
	return problem
}

// afterUnknownMutation preserves an existing zero concern. The call may
// initialize the value, but unknown effects cannot establish that guarantee.
func (problem *zeroProblem) afterUnknownMutation(pos token.Pos, operation, target string) *zeroProblem {
	if problem == nil {
		return nil
	}
	return problem.uncertain().step("mutation", pos,
		operation+" may modify "+target+"; nonzero initialization afterward is unproven")
}

func (c *zeroChecker) zeroType(t types.Type, path string, use valueUse) *zeroProblem {
	visit := zeroTypeVisit{t, use}
	problem, cached := c.zeroTypes[visit]
	if !cached {
		problem = c.zeroTypeShape(t, use)
		if c.zeroTypes == nil {
			c.zeroTypes = make(map[zeroTypeVisit]*zeroProblem)
		}
		c.zeroTypes[visit] = problem
	}
	if problem == nil {
		return nil
	}
	// Callers attach their own location and provenance to the cached shape.
	result := *problem
	result.path = fieldPath(path, result.path)
	return &result
}

func (c *zeroChecker) zeroTypeShape(t types.Type, use valueUse) *zeroProblem {
	if optionalPayload(t) != nil {
		return nil
	}
	if _, pointer := types.Unalias(t).(*types.Pointer); pointer {
		return nil
	}
	if p := c.policies.lookup(t); p != nil && !p.fact.ZeroValid {
		return &zeroProblem{name: p.name, typ: p.typ, reason: reasonZeroValue}
	}
	use = c.useForType(t, use)
	switch shape := t.Underlying().(type) {
	case *types.Struct:
		return c.zeroFields(t, "", use)
	case *types.Array:
		if shape.Len() != 0 {
			return c.zeroType(shape.Elem(), "[0]", use)
		}
	}
	return nil
}

func (c *zeroChecker) zeroFields(t types.Type, path string, use valueUse) *zeroProblem {
	for selected := range c.jsonShape.fields(t, use.json()) {
		if !selected.indirect {
			if problem := c.zeroType(selected.field.Type(), fieldPath(path, selected.path), use); problem != nil {
				return problem
			}
		}
	}
	return nil
}

func fieldPath(parent, field string) string {
	if field == "" {
		return parent
	}
	if strings.HasPrefix(field, "[") {
		return parent + field
	}
	return strings.TrimPrefix(parent+"."+field, ".")
}

func isErrorType(t types.Type) bool {
	return types.Implements(t, types.Universe.Lookup("error").Type().Underlying().(*types.Interface))
}

func isBuiltinError(t types.Type) bool {
	return types.Identical(t, types.Universe.Lookup("error").Type())
}

func (c *zeroChecker) errorStatus(t types.Type) bool {
	if c.policies.lookup(t) != nil {
		return false
	}
	switch t.Underlying().(type) {
	case *types.Interface, *types.Pointer, *types.Map, *types.Slice, *types.Chan, *types.Signature:
		return isErrorType(t)
	}
	return false
}

func zeroConstant(value *ssa.Const) bool {
	if value.Value == nil {
		return true
	}
	return constantZero(value.Value)
}

func constantZero(value constant.Value) bool {
	if value == nil {
		return false
	}
	switch value.Kind() {
	case constant.String:
		return constant.StringVal(value) == ""
	case constant.Bool:
		return !constant.BoolVal(value)
	case constant.Int, constant.Float:
		return constant.Sign(value) == 0
	case constant.Complex:
		return constant.Sign(constant.Real(value)) == 0 && constant.Sign(constant.Imag(value)) == 0
	}
	return false
}
