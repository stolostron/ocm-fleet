package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"slices"
)

type storageBinding struct {
	owner       ownership
	copied      *copiedStorage
	repacked    *repackedSlice
	descriptors *descriptorTargets
	slotAddress *sliceSlotAddress
	write       *descriptorWrite
	fresh       bool
	borrowed    storageReach
	mapValues   storageReach
	length      sliceLengthFact
}

type storageReach uint8

const (
	storageLocal storageReach = iota
	storageBorrowed
	storagePossiblyBorrowed
)

// A pointer copy shares its target set. Joining different pointer values
// creates a new set, even if both could name the same variables.
type descriptorTargets struct {
	targets           []descriptorTarget
	mayPointElsewhere bool
}

type descriptorTarget struct {
	variable *types.Var
	path     []int64 // Value members from the leaf back to the local variable.
}

type descriptorWrite struct {
	targets *descriptorTargets
	owner   ownership
}

type loopStorageEdges struct {
	breaks    storageEdge
	continues storageEdge
}

type choiceStorageEdges struct {
	exits    storageEdge
	nextCase storageEdge
}

type storageEdge struct {
	bindings map[*types.Var]storageBinding
	reached  bool
}

type storageUpdate struct {
	target   descriptorTarget
	binding  storageBinding
	possible bool
	slice    sliceWrite
}

// Check bindings in source order. A nested block can rebind outer variables.
func (c *checker) checkBlock(block *ast.BlockStmt, ancestors []ast.Node) bool {
	if len(ancestors) != 0 {
		if signature := functionSignature(c.pass.TypesInfo, ancestors[len(ancestors)-1]); signature != nil {
			for parameter := range signature.Params().Variables() {
				c.bindCallerStorage(parameter)
			}
			c.bindCallerStorage(signature.Recv())
		}
	}
	continues := c.checkStorageStatements(block.List, append(ancestors, block))
	c.leaveStorageScope(block)
	return continues
}

func (c *checker) bindCallerStorage(parameter *types.Var) {
	if parameter != nil && ownershipBearingValue(parameter.Type()) {
		c.setStorageBinding(parameter, storageBinding{borrowed: storageBorrowed})
	}
}

func (c *checker) checkStorageStatements(statements []ast.Stmt, ancestors []ast.Node) bool {
	for index, statement := range statements {
		if c.walkStorageStatement(statement, ancestors) {
			continue
		}
		// Still check direct constructions in unreachable statements without
		// carrying their bindings to a structured exit.
		loops, choices := c.loopEdges, c.choiceEdges
		c.loopEdges, c.choiceEdges, c.storageAliases = nil, nil, nil
		for _, remaining := range statements[index+1:] {
			c.walkStorageStatement(remaining, ancestors)
		}
		c.loopEdges, c.choiceEdges, c.storageAliases = loops, choices, nil
		return false
	}
	return true
}

func (c *checker) recordStorageBranch(branch *ast.BranchStmt, ancestors []ast.Node) {
	if branch.Label != nil || branch.Tok == token.GOTO {
		return // Jumps to labels have no local join.
	}
	for _, ancestor := range slices.Backward(ancestors) {
		var edge *storageEdge
		switch ancestor.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return
		case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			if branch.Tok == token.CONTINUE {
				continue
			}
			if c.choiceEdges != nil {
				edge = &c.choiceEdges.exits
				if branch.Tok == token.FALLTHROUGH {
					edge = &c.choiceEdges.nextCase
				}
			}
		case *ast.ForStmt, *ast.RangeStmt:
			if c.loopEdges != nil {
				edge = &c.loopEdges.breaks
				if branch.Tok == token.CONTINUE {
					edge = &c.loopEdges.continues
				}
			}
		default:
			continue
		}
		if edge != nil {
			c.joinStorageEdge(edge, ancestors)
		}
		return
	}
}

func (c *checker) checkSwitch(statement *ast.SwitchStmt, ancestors []ast.Node) bool {
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	if statement.Tag != nil {
		c.walk(statement.Tag, ancestors)
	}
	entries, maySkip := c.switchClauseEntries(statement)
	continues := c.checkStorageClauses(statement.Body, ancestors, entries, maySkip, storageBinding{})
	c.leaveStorageScope(statement)
	return continues
}

// A nil entry list leaves all clauses feasible. Otherwise use only constant
// equality and the two possible values of a boolean tag.
func (c *checker) switchClauseEntries(statement *ast.SwitchStmt) ([]bool, bool) {
	clauses := statement.Body.List
	if statement.Tag == nil {
		entries := make([]bool, len(clauses))
		return entries, c.markSwitchEntries(clauses, constant.MakeBool(true), entries)
	}
	tag := c.pass.TypesInfo.Types[statement.Tag]
	if tag.Value != nil {
		entries := make([]bool, len(clauses))
		return entries, c.markSwitchEntries(clauses, tag.Value, entries)
	}
	if basic, ok := tag.Type.Underlying().(*types.Basic); ok && basic.Kind() == types.Bool {
		entries := make([]bool, len(clauses))
		trueMaySkip := c.markSwitchEntries(clauses, constant.MakeBool(true), entries)
		falseMaySkip := c.markSwitchEntries(clauses, constant.MakeBool(false), entries)
		return entries, trueMaySkip || falseMaySkip
	}
	return nil, true
}

func (c *checker) markSwitchEntries(clauses []ast.Stmt, tag constant.Value, entries []bool) bool {
	defaultIndex := -1
	for index, member := range clauses {
		clause := member.(*ast.CaseClause)
		if len(clause.List) == 0 {
			defaultIndex = index
		}
		for _, expression := range clause.List {
			value := c.pass.TypesInfo.Types[expression].Value
			if value == nil {
				entries[index] = true
			} else if constant.Compare(tag, token.EQL, value) {
				entries[index] = true
				return false
			}
		}
	}
	if defaultIndex >= 0 {
		entries[defaultIndex] = true
		return false
	}
	return true
}

func (c *checker) checkTypeSwitch(statement *ast.TypeSwitchStmt, ancestors []ast.Node) bool {
	// The guard can use incoming bindings. Its clauses have separate scopes
	// for any storage they bind.
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	c.walk(statement.Assign, ancestors)
	var binding storageBinding
	if assignment, ok := statement.Assign.(*ast.AssignStmt); ok {
		if assertion, ok := ast.Unparen(assignment.Rhs[0]).(*ast.TypeAssertExpr); ok {
			base := c.boxedStorageBase(assertion.X)
			binding.repacked, binding.owner = c.repackedSource(base, ancestors)
			if binding.repacked == nil {
				binding.owner = c.storageOwner(base, ancestors)
			}
			binding.borrowed = c.borrowedStorage(assertion.X)
		}
	}
	continues := c.checkStorageClauses(statement.Body, ancestors, nil, true, binding)
	c.leaveStorageScope(statement)
	return continues
}

func (c *checker) checkStorageClauses(body *ast.BlockStmt, ancestors []ast.Node, entries []bool, maySkip bool, binding storageBinding) bool {
	ancestors = append(ancestors, body)
	incoming, loops, outer := c.storageAliases, c.loopEdges, c.choiceEdges
	var edges choiceStorageEdges
	for index, member := range body.List {
		c.loopEdges, c.choiceEdges = loops, &edges
		direct := entries == nil || entries[index]
		reachable := direct || edges.nextCase.reached
		switch {
		case direct:
			c.storageAliases = maps.Clone(incoming)
			if edges.nextCase.reached {
				c.mergeStorageAliases(edges.nextCase.bindings, ancestors)
			}
		case reachable:
			c.storageAliases = edges.nextCase.bindings
		default:
			c.storageAliases, c.loopEdges, c.choiceEdges = nil, nil, nil
		}
		edges.nextCase = storageEdge{}
		clauseAncestors := append(ancestors, member)
		var statements []ast.Stmt
		switch clause := member.(type) {
		case *ast.CaseClause:
			maySkip = maySkip && len(clause.List) != 0
			for _, expression := range clause.List {
				c.walk(expression, clauseAncestors)
			}
			c.bindTypeSwitchStorage(clause, binding)
			statements = clause.Body
		case *ast.CommClause:
			if clause.Comm != nil {
				c.walkStorageStatement(clause.Comm, clauseAncestors)
			}
			statements = clause.Body
		}
		if c.checkStorageStatements(statements, clauseAncestors) && reachable {
			c.leaveStorageScope(member)
			c.joinStorageEdge(&edges.exits, ancestors)
		}
		discardStorageLocals(edges.nextCase.bindings, member)
	}
	// A switch can miss every case. A select can only continue through a clause.
	if maySkip {
		c.storageAliases = incoming
		c.joinStorageEdge(&edges.exits, ancestors)
	}
	c.storageAliases, c.loopEdges, c.choiceEdges = edges.exits.bindings, loops, outer
	discardStorageLocals(c.storageAliases, body)
	return edges.exits.reached
}

func (c *checker) bindTypeSwitchStorage(clause *ast.CaseClause, binding storageBinding) {
	if binding == (storageBinding{}) {
		return
	}
	variable, _ := c.pass.TypesInfo.Implicits[clause].(*types.Var)
	if variable == nil {
		return
	}
	if len(clause.List) != 0 && !slices.ContainsFunc(clause.List, func(member ast.Expr) bool {
		t := operandUnderlying(c.pass.TypesInfo.TypeOf(member))
		return t != nil && (interfaceValueType(t) || containsMutableStorage(t, make(map[types.Type]bool)))
	}) {
		return
	}
	switch shape := operandUnderlying(variable.Type()).(type) {
	case *types.Array, *types.Struct:
		c.setStorageBinding(variable, storageBinding{copied: &copiedStorage{shape: shape, initial: binding}})
	default:
		c.setStorageBinding(variable, binding)
	}
}

func (c *checker) checkFor(statement *ast.ForStmt, ancestors []ast.Node) bool {
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	incoming := c.storageAliases
	c.storageAliases = maps.Clone(incoming)
	c.widenLoopLengths(statement.Body, statement.Post, incoming)
	if statement.Cond != nil {
		c.walk(statement.Cond, ancestors)
	}
	var fillEntry map[*types.Var]storageBinding
	source, fillIndex := c.countedSliceIteration(statement)
	if source != nil && c.completeSliceFill(statement.Body, source, fillIndex, nil, ancestors) {
		fillEntry = maps.Clone(c.storageAliases)
	}
	// The first body entry precedes the post statement. A post rebind cannot
	// erase the protected owner that reaches that entry. Writes in the body
	// use the entry bindings and can miss an owner introduced only on a back edge.
	edges, fallsThrough := c.checkLoopBody(statement.Body, ancestors)
	canContinue := edges.continues.reached || fallsThrough
	discardStorageLocals(edges.continues.bindings, statement.Body)
	// The post sees ordinary fallthrough and continue edges. A return
	// ends its path before the back edge, even if another path continues.
	if !fallsThrough {
		c.storageAliases = edges.continues.bindings
	} else if edges.continues.reached {
		c.mergeStorageAliases(edges.continues.bindings, ancestors)
	}
	if statement.Post != nil {
		if canContinue {
			c.walkStorageStatement(statement.Post, ancestors)
		} else {
			c.walk(statement.Post, ancestors)
		}
	}
	if fillEntry != nil {
		c.storageAliases = fillEntry
		c.applyCompleteSliceFill(statement.Body, fillIndex, nil, source, ancestors)
		c.leaveStorageScope(statement)
		return true
	}
	condition := c.pass.TypesInfo.Types[statement.Cond].Value
	discardStorageLocals(edges.breaks.bindings, statement)
	unconditional := statement.Cond == nil || condition != nil && constant.BoolVal(condition)
	switch {
	case unconditional:
		c.storageAliases = edges.breaks.bindings
	case condition != nil:
		c.storageAliases = incoming
	default:
		backEdge := c.storageAliases
		c.storageAliases = incoming
		if canContinue {
			c.mergeStorageAliases(backEdge, ancestors)
		}
		if edges.breaks.reached {
			c.mergeStorageAliases(edges.breaks.bindings, ancestors)
		}
	}
	c.leaveStorageScope(statement)
	return !unconditional || edges.breaks.reached
}

func (c *checker) checkRange(statement *ast.RangeStmt, ancestors []ast.Node) {
	ancestors = append(ancestors, statement)
	var bindings [2]*types.Var
	for index, target := range [...]ast.Expr{statement.Key, statement.Value} {
		if target != nil {
			c.walk(target, ancestors)
			if identifier, ok := ast.Unparen(target).(*ast.Ident); ok {
				bindings[index] = c.localStorageVariable(identifier, true)
			}
		}
	}
	c.walk(statement.X, ancestors)
	incoming := c.storageAliases
	c.storageAliases = maps.Clone(incoming)
	if bindings[0] != nil || bindings[1] != nil {
		shape := operandUnderlying(c.pass.TypesInfo.TypeOf(statement.X))
		_, mapping := shape.(*types.Map)
		var source storageBinding
		switch shape := shape.(type) {
		case *types.Map:
			source.owner = c.storageBindingOwner(statement.X, ancestors)
			source.borrowed = c.borrowedStorage(statement.X)
		case *types.Slice:
			if ownershipBearingValue(shape.Elem()) {
				source = c.rangeSliceElement(statement.X, shape.Elem(), ancestors)
			}
		case *types.Array:
			source.owner = c.storageOwner(statement.X, ancestors)
		case *types.Pointer:
			if _, array := shape.Elem().Underlying().(*types.Array); array {
				source.owner = c.storageBindingOwner(statement.X, ancestors)
			}
		}
		for index, variable := range bindings {
			if variable == nil {
				continue
			}
			var binding storageBinding
			if mapping || index == 1 {
				binding = source
			}
			if mapping && index == 1 {
				binding.borrowed = c.mapRangeValueReach(statement.X)
			}
			carriesReference := ownershipBearingValue(variable.Type())
			if !carriesReference {
				binding.borrowed = storageLocal
			}
			switch shape := operandUnderlying(variable.Type()); shape.(type) {
			case *types.Struct, *types.Array:
				if carriesReference {
					binding = storageBinding{copied: copiedStorageWithDefault(shape, binding)}
				} else {
					binding = storageBinding{}
				}
			}
			c.setStorageBinding(variable, binding)
		}
	}
	c.widenLoopLengths(statement.Body, nil, incoming)
	var fillEntry map[*types.Var]storageBinding
	var fillIndex *types.Var
	if key, ok := ast.Unparen(statement.Key).(*ast.Ident); statement.Tok == token.DEFINE && ok && key.Name != "_" {
		fillIndex, _ = c.pass.TypesInfo.Defs[key].(*types.Var)
		source := statement.X
		if operand := c.sliceLengthOperand(source); operand != nil {
			source = operand
		}
		if c.completeSliceFill(statement.Body, source, fillIndex, bindings[1], ancestors) {
			fillEntry = maps.Clone(c.storageAliases)
		}
	}
	edges, fallsThrough := c.checkLoopBody(statement.Body, ancestors)
	if fillEntry != nil {
		c.storageAliases = fillEntry
		c.applyCompleteSliceFill(statement.Body, fillIndex, bindings[1], statement.X, ancestors)
		c.leaveStorageScope(statement)
		return
	}
	c.leaveStorageScope(statement)
	bodyAliases := c.storageAliases
	c.storageAliases = incoming
	if fallsThrough {
		// The incoming owners can still reach later uses if the range is empty.
		c.mergeStorageAliases(bodyAliases, ancestors)
	}
	// The iteration that continues can be the last one.
	if edges.continues.reached {
		discardStorageLocals(edges.continues.bindings, statement)
		c.mergeStorageAliases(edges.continues.bindings, ancestors)
	}
	if edges.breaks.reached {
		discardStorageLocals(edges.breaks.bindings, statement)
		c.mergeStorageAliases(edges.breaks.bindings, ancestors)
	}
}

func (c *checker) checkLoopBody(body *ast.BlockStmt, ancestors []ast.Node) (loopStorageEdges, bool) {
	var edges loopStorageEdges
	outer := c.loopEdges
	c.loopEdges = &edges
	continues := c.checkBlock(body, ancestors)
	c.loopEdges = outer
	return edges, continues
}

func discardStorageLocals(bindings map[*types.Var]storageBinding, node ast.Node) {
	pruneStorageLocals(bindings, func(variable *types.Var) bool {
		scope := variable.Parent()
		return scope != nil && scope.Pos() >= node.Pos() && scope.End() <= node.End()
	})
}

// Descriptor pointers reachable from outside a scope keep their targets live.
func pruneStorageLocals(bindings map[*types.Var]storageBinding, local func(*types.Var) bool) {
	var live map[*types.Var]bool
	var visited map[*copiedStorage]bool
	var slicesSeen map[*repackedSlice]bool
	var retain func(storageBinding)
	retain = func(binding storageBinding) {
		if target := binding.slotAddress; target != nil {
			retain(storageBinding{repacked: target.slice})
		}
		if slice := binding.repacked; slice != nil && !slicesSeen[slice] {
			if slicesSeen == nil {
				slicesSeen = make(map[*repackedSlice]bool)
			}
			slicesSeen[slice] = true
			for _, view := range slice.views {
				for _, slot := range view.slots {
					retain(slot.binding)
				}
			}
		}
		if copy := binding.copied; copy != nil && len(copy.members) != 0 && !visited[copy] {
			if visited == nil {
				visited = make(map[*copiedStorage]bool)
			}
			visited[copy] = true
			for _, member := range copy.members {
				retain(member)
			}
		}
		if targets := binding.descriptors; targets != nil {
			for _, target := range targets.targets {
				if live[target.variable] {
					continue
				}
				if live == nil {
					live = make(map[*types.Var]bool)
				}
				live[target.variable] = true
				retain(bindings[target.variable])
			}
		}
	}
	for variable, binding := range bindings {
		if !local(variable) {
			retain(binding)
		}
	}
	for variable := range bindings {
		if local(variable) && !live[variable] {
			delete(bindings, variable)
		}
	}
}

// Evaluate the right operand on its own path when its execution is conditional.
func (c *checker) walkShortCircuit(comparison *ast.BinaryExpr, ancestors []ast.Node) {
	c.walk(comparison.X, ancestors)
	left := c.pass.TypesInfo.Types[comparison.X].Value
	if left != nil && constant.BoolVal(left) == (comparison.Op == token.LAND) {
		c.walk(comparison.Y, ancestors)
		return
	}
	skipped := c.storageAliases
	c.storageAliases = maps.Clone(skipped)
	c.walk(comparison.Y, ancestors)
	evaluated := c.storageAliases
	c.storageAliases = skipped
	if left == nil {
		c.mergeStorageAliases(evaluated, ancestors)
	}
}

func (c *checker) checkIf(statement *ast.IfStmt, ancestors []ast.Node) bool {
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	c.walk(statement.Cond, ancestors)
	condition := c.pass.TypesInfo.Types[statement.Cond].Value
	loops, choices := c.loopEdges, c.choiceEdges
	thenReachable := condition == nil || constant.BoolVal(condition)
	elseReachable := condition == nil || !constant.BoolVal(condition)
	elseAliases := c.storageAliases
	c.storageAliases = maps.Clone(elseAliases)
	if !thenReachable {
		c.loopEdges, c.choiceEdges = nil, nil
	}
	thenContinues := c.checkBlock(statement.Body, ancestors) && thenReachable
	c.loopEdges, c.choiceEdges = loops, choices
	thenAliases := c.storageAliases

	c.storageAliases = elseAliases
	elseContinues := elseReachable
	if statement.Else != nil {
		if !elseReachable {
			c.loopEdges, c.choiceEdges = nil, nil
		}
		elseContinues = c.walkStorageStatement(statement.Else, ancestors) && elseReachable
		c.loopEdges, c.choiceEdges = loops, choices
	}
	if !elseContinues {
		c.storageAliases = thenAliases
	} else if thenContinues {
		c.mergeStorageAliases(thenAliases, ancestors)
	}
	c.leaveStorageScope(statement)
	return thenContinues || elseContinues
}

func (c *checker) joinStorageEdge(exit *storageEdge, ancestors []ast.Node) {
	if exit.reached {
		bindings := c.storageAliases
		c.storageAliases = exit.bindings
		c.mergeStorageAliases(bindings, ancestors)
	}
	exit.bindings = c.storageAliases
	exit.reached = true
}

// Both paths reach this join, including paths with no tracked bindings.
// Descriptor addresses resolve against their current bindings at use.
func (c *checker) mergeStorageAliases(aliases map[*types.Var]storageBinding, ancestors []ast.Node) {
	var joined sliceJoins
	for variable, prior := range c.storageAliases {
		if _, present := aliases[variable]; !present {
			c.setStorageBinding(variable, c.mergeStorageBinding(prior, storageBinding{}, ancestors, &joined))
		}
	}
	for variable, binding := range aliases {
		prior := c.storageAliases[variable]
		if prior != binding {
			c.setStorageBinding(variable, c.mergeStorageBinding(prior, binding, ancestors, &joined))
		}
	}
}

func (c *checker) mergeStorageBinding(prior, incoming storageBinding, ancestors []ast.Node, joined *sliceJoins) storageBinding {
	prior.copied = c.mergeCopiedStorage(prior, incoming, ancestors, joined)
	prior.owner = c.joinOwnership(prior.owner, incoming.owner, ancestors)
	prior.repacked = c.mergeRepackedSlices(prior.repacked, incoming.repacked, ancestors, joined)
	prior.slotAddress = c.mergeSlotAddress(prior.slotAddress, incoming.slotAddress, ancestors, joined)
	if prior.write != incoming.write {
		prior.write = nil
	}
	prior.descriptors = mergeDescriptorTargets(prior.descriptors, incoming.descriptors)
	prior.fresh = prior.fresh && incoming.fresh
	prior.borrowed = joinStorageReach(prior.borrowed, incoming.borrowed)
	prior.mapValues = joinStorageReach(prior.mapValues, incoming.mapValues)
	if prior.length != incoming.length {
		bounds := fixedSliceLength(unknownSliceBound)
		if prior.length.tracked && incoming.length.tracked {
			if prior.length.length == incoming.length.length {
				bounds.length = prior.length.length
			}
			if prior.length.capacity == incoming.length.capacity {
				bounds.capacity = prior.length.capacity
			}
		}
		if prior.length.tracked && incoming.length.tracked && prior.length.maxLength >= 0 && incoming.length.maxLength >= 0 {
			bounds.maxLength = max(prior.length.maxLength, incoming.length.maxLength)
		}
		prior.length = bounds
	}
	return prior
}

func joinStorageReach(first, second storageReach) storageReach {
	if first == second {
		return first
	}
	return storagePossiblyBorrowed
}

// An owner survives a branch join if either path reaches it. The claim is
// definite only when both paths establish the same owner.
func (c *checker) joinOwnership(first, second ownership, ancestors []ast.Node) ownership {
	if first == second {
		return first
	}
	result := first
	if second.policy != nil && (first.policy == nil || !c.approved(second.policy, ancestors) || c.approved(first.policy, ancestors)) {
		result = second
	}
	result.possible = true
	return result
}

func mergeDescriptorTargets(first, second *descriptorTargets) *descriptorTargets {
	if first == second {
		return first
	}
	if first == nil {
		first, second = second, first
	}
	if second == nil {
		return &descriptorTargets{targets: first.targets, mayPointElsewhere: true}
	}
	targets := slices.Clone(first.targets)
	for _, target := range second.targets {
		if !slices.ContainsFunc(targets, func(prior descriptorTarget) bool {
			return prior.variable == target.variable && slices.Equal(prior.path, target.path)
		}) {
			targets = append(targets, target)
		}
	}
	return &descriptorTargets{targets: targets, mayPointElsewhere: first.mayPointElsewhere || second.mayPointElsewhere}
}

// Check the body with the bindings available at its known invocation or, for
// a closure that can escape, at the literal. Keep the caller's bindings intact.
func (c *checker) checkClosure(literal *ast.FuncLit, ancestors []ast.Node) {
	outer := c.storageAliases
	c.storageAliases = maps.Clone(outer)
	ancestors = append(ancestors, literal)
	c.walk(literal.Type, ancestors)
	c.walk(literal.Body, ancestors)
	c.storageAliases = outer
}

func (c *checker) leaveStorageScope(node ast.Node) {
	scope := c.pass.TypesInfo.Scopes[node]
	if scope == nil {
		// The type checker associates a function body's scope with its type.
		c.storageAliases = nil
		return
	}
	pruneStorageLocals(c.storageAliases, func(variable *types.Var) bool { return variable.Parent() == scope })
}

func (c *checker) walkStorageStatement(statement ast.Stmt, ancestors []ast.Node) bool {
	// A statement binds the append result evaluated by its RHS, even if the
	// append itself or a later operand changed a slot in the old backing.
	previousAppends := c.appendResults
	c.appendResults = nil
	defer func() { c.appendResults = previousAppends }()
	switch statement := statement.(type) {
	case *ast.BlockStmt:
		return c.checkBlock(statement, ancestors)
	case *ast.IfStmt:
		return c.checkIf(statement, ancestors)
	case *ast.ForStmt:
		return c.checkFor(statement, ancestors)
	case *ast.RangeStmt:
		c.checkRangeTransfers(statement, ancestors)
		c.checkRange(statement, ancestors)
	case *ast.SwitchStmt:
		return c.checkSwitch(statement, ancestors)
	case *ast.TypeSwitchStmt:
		return c.checkTypeSwitch(statement, ancestors)
	case *ast.SelectStmt:
		return c.checkStorageClauses(statement.Body, append(ancestors, statement), nil, false, storageBinding{})
	case *ast.BranchStmt:
		c.recordStorageBranch(statement, ancestors)
		c.storageAliases = nil
		return statement.Tok == token.GOTO
	case *ast.DeclStmt:
		if declaration, ok := statement.Decl.(*ast.GenDecl); ok && declaration.Tok == token.VAR {
			declarationAncestors := append(ancestors, statement, declaration)
			for _, spec := range declaration.Specs {
				spec := spec.(*ast.ValueSpec)
				c.walk(spec, declarationAncestors)
				c.bindLocalStorage(len(spec.Names), func(index int) ast.Expr { return spec.Names[index] }, spec.Values, declarationAncestors, nil)
			}
		} else {
			c.walk(statement, ancestors)
		}
	case *ast.AssignStmt:
		c.walk(statement, ancestors)
		if statement.Tok == token.ASSIGN || statement.Tok == token.DEFINE {
			c.bindLocalStorage(len(statement.Lhs), func(index int) ast.Expr { return statement.Lhs[index] }, statement.Rhs, ancestors, nil)
		}
	case *ast.ExprStmt:
		c.walk(statement, ancestors)
		if call, ok := ast.Unparen(statement.X).(*ast.CallExpr); ok {
			c.applyStorageClosure(call, ancestors)
			if builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin); ok {
				switch builtin.Name() {
				case "panic":
					return false
				}
			}
		}
	case *ast.ReturnStmt:
		c.walk(statement, ancestors)
		return false
	case *ast.IncDecStmt, *ast.EmptyStmt, *ast.SendStmt, *ast.DeferStmt, *ast.GoStmt:
		c.walk(statement, ancestors)
	default:
		// A label can be entered by a jump with other reaching bindings.
		c.storageAliases = nil
		c.walk(statement, ancestors)
		c.storageAliases = nil
	}
	return true
}

func (c *checker) applyStorageClosure(call *ast.CallExpr, ancestors []ast.Node) {
	var literal *ast.FuncLit
	switch callee := ast.Unparen(call.Fun).(type) {
	case *ast.FuncLit:
		literal = callee
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.Uses[callee].(*types.Var)
		if definition := c.closureDefs[variable]; definition != nil && c.singleFunctionUse(variable) {
			literal = definition
		}
	}
	if literal != nil {
		if variable, owner := c.closureRebind(literal, ancestors); variable != nil {
			c.setStorageAlias(variable, owner)
		}
	}
}

// A straight-line closure can rebind a captured descriptor on a direct call.
// Allow one replacement with a known owner or fresh storage, and scalar
// element stores with constant operands.
// Other effects leave the possible ownership in place.
func (c *checker) closureRebind(literal *ast.FuncLit, ancestors []ast.Node) (*types.Var, ownership) {
	info := c.pass.TypesInfo
	var replaced *types.Var
	var owner ownership
	for _, statement := range literal.Body.List {
		assignment, ok := statement.(*ast.AssignStmt)
		if !ok || assignment.Tok != token.ASSIGN || len(assignment.Lhs) != 1 || len(assignment.Rhs) != 1 {
			return nil, ownership{}
		}
		source := assignment.Rhs[0]
		switch target := ast.Unparen(assignment.Lhs[0]).(type) {
		case *ast.Ident:
			if replaced != nil {
				return nil, ownership{}
			}
			replaced = c.localStorageVariable(target, false)
			if replaced == nil || replaced.Pos() >= literal.Pos() {
				return nil, ownership{}
			}
			owner = c.storageBindingOwner(source, ancestors)
			if owner.policy == nil && !c.freshStorageReplacement(source) {
				return nil, ownership{}
			}
		case *ast.IndexExpr:
			if _, named := ast.Unparen(target.X).(*ast.Ident); !named || info.Types[target.Index].Value == nil || info.Types[source].Value == nil {
				return nil, ownership{}
			}
		default:
			return nil, ownership{}
		}
	}
	return replaced, owner
}

func (c *checker) freshStorageReplacement(value ast.Expr) bool {
	info := c.pass.TypesInfo
	if c.nilStorage(value) {
		return true
	}
	switch operandUnderlying(info.TypeOf(value)).(type) {
	case *types.Slice, *types.Map:
		switch expression := ast.Unparen(value).(type) {
		case *ast.Ident:
			variable, _ := info.ObjectOf(expression).(*types.Var)
			return c.storageAliases[variable].fresh
		case *ast.CompositeLit:
			return true
		case *ast.CallExpr:
			builtin, ok := expressionObject(info, expression.Fun).(*types.Builtin)
			return ok && builtin.Name() == "make"
		}
	}
	return false
}

// Any additional use could change the function variable or pass it outside
// the scope of the direct call. Count uses once when first needed.
func (c *checker) singleFunctionUse(variable *types.Var) bool {
	if c.functionUses == nil {
		c.functionUses = make(map[*types.Var]int)
		for _, object := range c.pass.TypesInfo.Uses {
			if local, ok := object.(*types.Var); ok {
				if _, function := local.Type().Underlying().(*types.Signature); function {
					c.functionUses[local]++
				}
			}
		}
	}
	return c.functionUses[variable] == 1
}

func (c *checker) closureCheckedAtInvocation(literal *ast.FuncLit, ancestors []ast.Node) bool {
	for _, node := range slices.Backward(ancestors) {
		switch node := node.(type) {
		case *ast.ParenExpr:
			continue
		case *ast.AssignStmt:
			if node.Tok == token.DEFINE && len(node.Lhs) == len(node.Rhs) {
				for index, source := range node.Rhs {
					if ast.Unparen(source) == literal {
						identifier, _ := node.Lhs[index].(*ast.Ident)
						variable, _ := c.pass.TypesInfo.Defs[identifier].(*types.Var)
						return c.directClosureCall(variable) != nil
					}
				}
			}
		case *ast.ValueSpec:
			if len(node.Names) == len(node.Values) {
				for index, source := range node.Values {
					if ast.Unparen(source) == literal {
						variable, _ := c.pass.TypesInfo.Defs[node.Names[index]].(*types.Var)
						return c.directClosureCall(variable) != nil
					}
				}
			}
		}
		break
	}
	return false
}

func (c *checker) directClosureCall(variable *types.Var) *ast.CallExpr {
	if variable == nil || variable.Parent() == c.pass.Pkg.Scope() || !c.singleFunctionUse(variable) {
		return nil
	}
	if c.directCalls == nil {
		c.directCalls = make(map[*types.Var]*ast.CallExpr)
		scheduled := make(map[*ast.CallExpr]bool)
		for _, file := range c.pass.Files {
			for node := range ast.Preorder(file) {
				switch node := node.(type) {
				case *ast.DeferStmt:
					scheduled[node.Call] = true
				case *ast.GoStmt:
					scheduled[node.Call] = true
				case *ast.CallExpr:
					if identifier, ok := ast.Unparen(node.Fun).(*ast.Ident); ok && !scheduled[node] {
						if callee, ok := c.pass.TypesInfo.Uses[identifier].(*types.Var); ok && c.functionUses[callee] == 1 {
							c.directCalls[callee] = node
						}
					}
				}
			}
		}
	}
	return c.directCalls[variable]
}

// A copied value retains its owner. A local descriptor pointer resolves the
// owner from the descriptor's binding at the point of use.
func (c *checker) bindLocalStorage(count int, target func(int) ast.Expr, sources []ast.Expr, ancestors []ast.Node, fill *sliceFillReplay) {
	var updates []storageUpdate
	for index := range count {
		var source ast.Expr
		if len(sources) == count {
			source = sources[index]
		}
		var destinations []descriptorTarget
		var selected *descriptorTargets
		possible := false
		switch destination := ast.Unparen(target(index)).(type) {
		case *ast.Ident:
			if variable := c.localStorageVariable(destination, true); variable != nil {
				destinations = []descriptorTarget{{variable: variable}}
			} else if source != nil {
				c.bindStorageClosure(destination, source)
			}
		case *ast.StarExpr:
			binding := c.descriptorBinding(destination.X)
			if binding.slotAddress != nil && source != nil {
				if write := c.sliceAssignment(destination, source, ancestors, fill); write.destination != nil {
					updates = append(updates, storageUpdate{slice: write})
				}
				continue
			}
			if binding.descriptors != nil {
				destinations = binding.descriptors.targets
				possible = len(destinations) > 1 || binding.descriptors.mayPointElsewhere || binding.owner.policy != nil
				if possible && binding.owner.policy == nil {
					selected = binding.descriptors
				}
			}
		case *ast.SelectorExpr, *ast.IndexExpr:
			if source != nil {
				if target, ok := c.copiedLocation(destination); ok {
					if ownershipBearingValue(c.pass.TypesInfo.TypeOf(destination)) {
						replacement := c.memberStorageReplacement(source, ancestors)
						updates = append(updates, storageUpdate{target: target, binding: replacement})
					}
				} else if write := c.sliceAssignment(destination, source, ancestors, fill); write.destination != nil {
					updates = append(updates, storageUpdate{slice: write})
				}
			}
		}
		if len(destinations) == 0 {
			continue
		}
		shape := operandUnderlying(c.pass.TypesInfo.TypeOf(target(index)))
		if index == 0 && count == 2 && len(sources) == 1 {
			switch expression := ast.Unparen(sources[0]).(type) {
			case *ast.IndexExpr:
				if _, mapping := operandUnderlying(c.pass.TypesInfo.TypeOf(expression.X)).(*types.Map); mapping {
					// The lookup expression has a tuple type in this form.
					// Value copies use the selection. Reference values retain
					// the container's owner directly.
					switch shape.(type) {
					case *types.Struct, *types.Array:
						source = expression
					default:
						source = expression.X
					}
				}
			case *ast.TypeAssertExpr:
				source = expression
			}
		}
		var value storageBinding
		switch shape.(type) {
		case *types.Pointer:
			value = c.pointerStorage(source, ancestors)
		case *types.Struct, *types.Array:
			value.copied = c.copiedStorageSource(source, shape, ancestors)
		}
		switch shape.(type) {
		case *types.Slice, *types.Interface:
			if repacked, owner := c.repackedSource(source, ancestors); repacked != nil {
				value.repacked, value.owner = repacked, owner
			}
		}
		if value == (storageBinding{}) {
			value.owner = c.storageBindingOwner(source, ancestors)
		}
		if source != nil {
			if _, slice := shape.(*types.Slice); slice {
				value.length = c.sliceLengthForBinding(source)
			}
			value.fresh = c.freshStorageReplacement(source)
			value.borrowed = c.borrowedStorage(source)
			if _, mapping := shape.(*types.Map); mapping {
				if literal, ok := c.withoutStorageWrappers(source).(*ast.CompositeLit); ok {
					if reach := c.literalMapValueReach(literal); reach != storageLocal && c.readOnlyRangeMap(destinations[0].variable) {
						value.mapValues = reach
					}
				}
			}
		} else if _, slice := shape.(*types.Slice); slice && len(sources) == 0 {
			value.length = fixedSliceLength(0)
			value.fresh = true
		}
		var write *descriptorWrite
		if selected != nil && source != nil && (value.owner.policy != nil || c.freshStorageReplacement(source)) {
			write = &descriptorWrite{selected, value.owner}
		}
		for _, destination := range destinations {
			// An independent value can clear an owner queued for an earlier target.
			if value != (storageBinding{}) || c.descriptorStorage(destination) != (storageBinding{}) || len(updates) != 0 {
				replacement := value
				replacement.write = write
				updates = append(updates, storageUpdate{target: destination, binding: replacement, possible: possible})
			}
		}
	}
	// Evaluate every source before applying the writes in assignment order.
	for index, update := range updates {
		if update.slice.destination != nil {
			c.applySliceWrite(update.slice, ancestors, updates[index+1:])
			continue
		}
		value := update.binding
		if update.possible {
			value = c.mergeStorageBinding(c.descriptorStorage(update.target), value, ancestors, nil)
			value.write = update.binding.write
		}
		root := c.storageAliases[update.target.variable]
		c.setStorageBinding(update.target.variable, replaceDescriptor(root, update.target.variable.Type(), update.target.path, value))
	}
}

func (c *checker) memberStorageReplacement(source ast.Expr, ancestors []ast.Node) storageBinding {
	if binding, ok := c.projectedMember(source); ok {
		return binding
	}
	if shape := operandUnderlying(c.pass.TypesInfo.TypeOf(source)); shape != nil {
		switch shape.(type) {
		case *types.Struct, *types.Array:
			return storageBinding{copied: c.copiedStorageSource(source, shape, ancestors)}
		case *types.Pointer:
			if binding := c.pointerStorage(source, ancestors); binding.descriptors != nil || binding.slotAddress != nil {
				return binding
			}
		}
	}
	var length sliceLengthFact
	if _, slice := operandUnderlying(c.pass.TypesInfo.TypeOf(source)).(*types.Slice); slice {
		length = c.sliceLengthForBinding(source)
	}
	if slice, owner := c.repackedSource(source, ancestors); slice != nil {
		return storageBinding{repacked: slice, owner: owner, borrowed: c.borrowedStorage(source), length: length}
	}
	return storageBinding{owner: c.storageBindingOwner(source, ancestors), borrowed: c.borrowedStorage(source), length: length}
}

func (c *checker) descriptorStorage(target descriptorTarget) storageBinding {
	return bindingAtPath(c.storageAliases[target.variable], target.path)
}

func bindingAtPath(binding storageBinding, path []int64) storageBinding {
	for _, member := range slices.Backward(path) {
		if binding.copied != nil {
			binding = binding.copied.member(member)
		} else {
			binding = storageBinding{owner: binding.owner, borrowed: binding.borrowed}
		}
	}
	return binding
}

func replaceDescriptor(binding storageBinding, t types.Type, path []int64, value storageBinding) storageBinding {
	if len(path) == 0 {
		return value
	}
	index := path[len(path)-1]
	copy := binding.copied
	if copy == nil {
		copy = &copiedStorage{shape: operandUnderlying(t), initial: storageBinding{owner: binding.owner, borrowed: binding.borrowed}}
	}
	member := replaceDescriptor(copy.member(index), memberType(t, index), path[:len(path)-1], value)
	if member != copy.member(index) {
		binding.copied = copy.withMember(index, member)
	}
	return binding
}

// Project the backing storage of a copied reference. A value member can
// override the caller's backing when its descriptor is replaced locally.
func (c *checker) borrowedStorage(source ast.Expr) storageReach {
	for {
		switch value := c.withoutStorageWrappers(source).(type) {
		case *ast.Ident:
			variable, _ := c.pass.TypesInfo.ObjectOf(value).(*types.Var)
			if packageVariable(variable) {
				return storageBorrowed
			}
			return c.storageAliases[variable].borrowed
		case *ast.SelectorExpr:
			if binding, found := c.projectedMember(value); found {
				return binding.borrowed
			}
			if selection := c.pass.TypesInfo.Selections[value]; selection != nil && selection.Kind() == types.FieldVal {
				source = value.X
				continue
			}
			if variable, _ := expressionObject(c.pass.TypesInfo, value).(*types.Var); packageVariable(variable) {
				return storageBorrowed
			}
		case *ast.IndexExpr:
			if binding, found := c.projectedMember(value); found {
				return binding.borrowed
			}
			source = value.X
			continue
		case *ast.TypeAssertExpr:
			if value.Type != nil && ownershipBearingValue(c.pass.TypesInfo.TypeOf(value.Type)) {
				source = value.X
				continue
			}
		case *ast.CallExpr:
			if c.appendCall(value) {
				return c.appendBorrowed(value)
			}
			if c.pass.TypesInfo.Types[value.Fun].IsType() && len(value.Args) == 1 &&
				interfaceValueType(c.pass.TypesInfo.TypeOf(value)) {
				source = value.Args[0]
				continue
			}
		case *ast.StarExpr:
			if binding, found := c.projectedMember(value); found {
				return binding.borrowed
			}
			if targets := c.descriptorBinding(value.X).descriptors; targets != nil {
				var reach storageReach
				for index, target := range targets.targets {
					current := c.descriptorStorage(target).borrowed
					if index == 0 && !targets.mayPointElsewhere {
						reach = current
					} else if reach != current {
						reach = storagePossiblyBorrowed
					}
				}
				return reach
			}
			source = value.X
			continue
		case *ast.SliceExpr:
			switch operandUnderlying(c.pass.TypesInfo.TypeOf(value.X)).(type) {
			case *types.Array:
				return c.storeDestination(value.X)
			case *types.Slice, *types.Pointer:
				source = value.X
				continue
			}
		}
		return storageLocal
	}
}

func (c *checker) storageBindingOwner(source ast.Expr, ancestors []ast.Node) ownership {
	if source == nil {
		return ownership{}
	}
	return c.storageOwner(c.storageReferenceExpression(source), ancestors)
}

func (c *checker) storageOwner(base ast.Expr, ancestors []ast.Node) ownership {
	if base == nil {
		return ownership{}
	}
	if owner := c.unapprovedOwner(base, ancestors); owner.policy != nil {
		return owner
	}
	// Remember the owner even when this function has permission. A closure
	// using the binding will have its own permission check.
	return c.unapprovedOwner(base, nil)
}

func (c *checker) bindingOwner(binding storageBinding, ancestors []ast.Node) ownership {
	if binding.copied != nil {
		return c.copiedStorageOwner(binding.copied, ancestors)
	}
	if owner := binding.owner; owner.policy != nil && !c.approved(owner.policy, ancestors) {
		return owner
	}
	if binding.repacked != nil {
		return c.repackedAccessOwner(binding.repacked, ancestors)
	}
	if target := binding.slotAddress; target != nil {
		return c.bindingOwner(c.slotAddressBinding(*target, storageBinding{}, ancestors), ancestors)
	}
	if write := c.selectedDescriptorWrite(binding.descriptors); write != nil {
		if write.owner.policy != nil && !c.approved(write.owner.policy, ancestors) {
			return write.owner
		}
		return ownership{}
	}
	if binding.descriptors == nil || c.resolvingDescriptors[binding.descriptors] {
		return ownership{}
	}
	if c.resolvingDescriptors == nil {
		c.resolvingDescriptors = make(map[*descriptorTargets]bool)
	}
	c.resolvingDescriptors[binding.descriptors] = true
	defer delete(c.resolvingDescriptors, binding.descriptors)
	var result ownership
	for index, target := range binding.descriptors.targets {
		owner := c.bindingOwner(c.descriptorStorage(target), ancestors)
		if index == 0 && !binding.descriptors.mayPointElsewhere {
			result = owner
		} else {
			result = c.joinOwnership(result, owner, ancestors)
		}
	}
	return result
}

// A write through the same selected pointer replaces the value seen through
// that pointer. Every candidate must still carry the write to use this fact.
func (c *checker) selectedDescriptorWrite(targets *descriptorTargets) *descriptorWrite {
	if targets == nil || len(targets.targets) < 2 && !targets.mayPointElsewhere {
		return nil
	}
	write := c.descriptorStorage(targets.targets[0]).write
	if write != nil && write.targets == targets && !slices.ContainsFunc(targets.targets[1:], func(target descriptorTarget) bool {
		return c.descriptorStorage(target).write != write
	}) {
		return write
	}
	return nil
}

func (c *checker) setStorageAlias(variable *types.Var, owner ownership) {
	c.setStorageBinding(variable, storageBinding{owner: owner})
}

func (c *checker) setStorageBinding(variable *types.Var, value storageBinding) {
	if value == (storageBinding{}) {
		delete(c.storageAliases, variable)
		return
	}
	if c.storageAliases == nil {
		c.storageAliases = make(map[*types.Var]storageBinding)
	}
	c.storageAliases[variable] = value
}

func (c *checker) descriptorBinding(value ast.Expr) storageBinding {
	switch value := c.withoutStorageWrappers(value).(type) {
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.ObjectOf(value).(*types.Var)
		return c.storageAliases[variable]
	case *ast.UnaryExpr:
		if value.Op == token.AND {
			if address, root, owner := c.sliceSlotAtExpression(value.X, nil); root != nil &&
				address.index != unknownSliceBound && owner.policy == nil && !address.slice.missing {
				return storageBinding{slotAddress: address.fixedSlotView()}
			}
			if variable := c.descriptorVariable(value.X); variable != nil {
				return storageBinding{descriptors: &descriptorTargets{targets: []descriptorTarget{{variable: variable}}}}
			}
			switch operandUnderlying(c.pass.TypesInfo.TypeOf(value.X)).(type) {
			case *types.Slice, *types.Map:
				if target, ok := c.copiedLocation(value.X); ok {
					return storageBinding{descriptors: &descriptorTargets{targets: []descriptorTarget{target}}}
				}
			}
		}
	case *ast.SelectorExpr, *ast.IndexExpr, *ast.StarExpr:
		if binding, found := c.projectedMember(value); found {
			return binding
		}
	}
	return storageBinding{}
}

func (c *checker) descriptorVariable(value ast.Expr) *types.Var {
	if identifier, ok := ast.Unparen(value).(*ast.Ident); ok {
		if variable := c.localStorageVariable(identifier, false); variable != nil {
			switch operandUnderlying(variable.Type()).(type) {
			case *types.Slice, *types.Map:
				return variable
			}
		}
	}
	return nil
}

func (c *checker) bindStorageClosure(identifier *ast.Ident, source ast.Expr) {
	literal, ok := ast.Unparen(source).(*ast.FuncLit)
	if !ok || identifier.Name == "_" {
		return
	}
	if variable, ok := c.pass.TypesInfo.Defs[identifier].(*types.Var); ok {
		if c.closureDefs == nil {
			c.closureDefs = make(map[*types.Var]*ast.FuncLit)
		}
		c.closureDefs[variable] = literal
	}
}

func (c *checker) localStorageVariable(identifier *ast.Ident, includeCopies bool) *types.Var {
	variable, ok := c.pass.TypesInfo.ObjectOf(identifier).(*types.Var)
	if !ok || identifier.Name == "_" || variable.Parent() == c.pass.Pkg.Scope() {
		return nil
	}
	switch operandUnderlying(variable.Type()).(type) {
	case *types.Pointer, *types.Slice, *types.Map, *types.Interface:
		return variable
	case *types.Array, *types.Struct:
		if includeCopies || c.storageAliases[variable].copied != nil {
			return variable
		}
	}
	return nil
}

func (c *checker) withoutStorageWrappers(value ast.Expr) ast.Expr {
	for {
		value = ast.Unparen(value)
		call, ok := value.(*ast.CallExpr)
		if !ok {
			return value
		}
		source := c.storageConversionSource(call)
		if source == nil {
			source = c.identityAppendSource(call)
		}
		if source == nil {
			return value
		}
		value = source
	}
}

// Matching slice and map shapes retain storage. A shallow struct conversion
// retains the origins of reference-valued fields selected from it.
func (c *checker) storageConversionSource(call *ast.CallExpr) ast.Expr {
	info := c.pass.TypesInfo
	if len(call.Args) != 1 || !info.Types[call.Fun].IsType() {
		return nil
	}
	source := operandUnderlying(info.TypeOf(call.Args[0]))
	target := operandUnderlying(info.TypeOf(call))
	switch source.(type) {
	case *types.Pointer:
		if _, pointer := target.(*types.Pointer); pointer {
			return call.Args[0]
		}
	case *types.Slice, *types.Map, *types.Struct:
		if types.IdenticalIgnoreTags(source, target) {
			return call.Args[0]
		}
	}
	return nil
}
