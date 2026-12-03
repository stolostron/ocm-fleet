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
	owner      *policy
	descriptor *types.Var
}

type storageUpdate struct {
	variable *types.Var
	binding  storageBinding
}

func (binding storageBinding) policy(aliases map[*types.Var]storageBinding) *policy {
	if binding.descriptor != nil {
		return aliases[binding.descriptor].owner
	}
	return binding.owner
}

// Check bindings in source order. A nested block can rebind outer variables.
func (c *checker) checkBlock(block *ast.BlockStmt, ancestors []ast.Node) {
	c.checkStorageStatements(block.List, append(ancestors, block))
	c.leaveStorageScope(block)
}

func (c *checker) checkStorageStatements(statements []ast.Stmt, ancestors []ast.Node) {
	for _, statement := range statements {
		switch statement := statement.(type) {
		case *ast.DeclStmt:
			if declaration, ok := statement.Decl.(*ast.GenDecl); ok && declaration.Tok == token.VAR {
				declarationAncestors := append(ancestors, statement, declaration)
				for _, spec := range declaration.Specs {
					spec := spec.(*ast.ValueSpec)
					c.walk(spec, declarationAncestors)
					c.bindLocalStorage(len(spec.Names), func(index int) ast.Expr { return spec.Names[index] }, spec.Values, declarationAncestors)
				}
				continue
			}
		case *ast.SelectStmt:
			incoming := c.storageAliases
			c.walk(statement, ancestors)
			c.storageAliases = incoming
			c.forgetStorageRebindings(statement)
			continue
		case *ast.BranchStmt:
			if statement.Tok == token.CONTINUE && statement.Label == nil && c.loopContinues != nil {
				bindings := c.storageAliases
				c.storageAliases = *c.loopContinues
				c.mergeStorageAliases(bindings, ancestors)
				*c.loopContinues = c.storageAliases
				c.storageAliases = nil
				continue
			}
			clear(c.storageAliases)
			c.walk(statement, ancestors)
			continue
		case *ast.AssignStmt, *ast.ExprStmt, *ast.IncDecStmt, *ast.EmptyStmt,
			*ast.ReturnStmt, *ast.SendStmt, *ast.DeferStmt, *ast.GoStmt,
			*ast.BlockStmt, *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt,
			*ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.CaseClause, *ast.CommClause:
		default:
			// Jumps and labels have no local join.
			clear(c.storageAliases)
			c.walk(statement, ancestors)
			clear(c.storageAliases)
			continue
		}
		c.walkStorageStatement(statement, ancestors)
	}
}

// Structured statements without an ownership join can retain incoming
// bindings that they never assign. Walk again only when an owner is in scope.
func (c *checker) forgetStorageRebindings(statement ast.Stmt) {
	if len(c.storageAliases) == 0 {
		return
	}
	forget := func(target ast.Expr) {
		if identifier, ok := ast.Unparen(target).(*ast.Ident); ok {
			variable, _ := c.pass.TypesInfo.Uses[identifier].(*types.Var)
			delete(c.storageAliases, variable)
		}
	}
	for node := range ast.Preorder(statement) {
		switch node := node.(type) {
		case *ast.AssignStmt:
			for _, target := range node.Lhs {
				forget(target)
			}
		case *ast.RangeStmt:
			if node.Tok == token.ASSIGN {
				forget(node.Key)
				forget(node.Value)
			}
		}
		if len(c.storageAliases) == 0 {
			return
		}
	}
}

func (c *checker) checkCaseClause(clause *ast.CaseClause, ancestors []ast.Node, variable *types.Var, owner *policy) {
	ancestors = append(ancestors, clause)
	for _, expression := range clause.List {
		c.walk(expression, ancestors)
	}
	c.checkStorageBody(clause.Body, ancestors, variable, owner)
}

func (c *checker) checkSwitch(statement *ast.SwitchStmt, ancestors []ast.Node) {
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	if statement.Tag != nil {
		c.walk(statement.Tag, ancestors)
	}
	c.checkStorageStatements(statement.Body.List, append(ancestors, statement.Body))
	c.leaveStorageScope(statement)
	c.forgetStorageRebindings(statement.Body)
}

func (c *checker) checkStorageBody(body []ast.Stmt, ancestors []ast.Node, variable *types.Var, owner *policy) {
	// Clauses track their local bindings independently.
	outer := c.storageAliases
	c.storageAliases = maps.Clone(outer)
	c.setStorageAlias(variable, owner)
	c.checkStorageStatements(body, ancestors)
	c.storageAliases = outer
}

func (c *checker) checkCommunicationClause(clause *ast.CommClause, ancestors []ast.Node) {
	ancestors = append(ancestors, clause)
	outer := c.storageAliases
	c.storageAliases = maps.Clone(outer)
	if clause.Comm != nil {
		c.walkStorageStatement(clause.Comm, ancestors)
	}
	c.checkStorageStatements(clause.Body, ancestors)
	c.storageAliases = outer
}

func (c *checker) checkTypeSwitch(statement *ast.TypeSwitchStmt, ancestors []ast.Node) {
	// The guard can use incoming bindings. Its clauses have separate scopes
	// for any storage they bind.
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	c.walk(statement.Assign, ancestors)
	var owner *policy
	if assignment, ok := statement.Assign.(*ast.AssignStmt); ok {
		if assertion, ok := ast.Unparen(assignment.Rhs[0]).(*ast.TypeAssertExpr); ok {
			owner = c.storageOwner(c.boxedStorageBase(assertion.X), ancestors)
		}
	}
	ancestors = append(ancestors, statement.Body)
	for _, member := range statement.Body.List {
		clause := member.(*ast.CaseClause)
		var variable *types.Var
		var clauseOwner *policy
		if owner != nil && (len(clause.List) == 0 || slices.ContainsFunc(clause.List, func(member ast.Expr) bool {
			switch operandUnderlying(c.pass.TypesInfo.TypeOf(member)).(type) {
			case *types.Pointer, *types.Slice, *types.Map, *types.Interface:
				return true
			}
			return false
		})) {
			variable, _ = c.pass.TypesInfo.Implicits[clause].(*types.Var)
			clauseOwner = owner
		}
		c.checkCaseClause(clause, ancestors, variable, clauseOwner)
	}
	c.leaveStorageScope(statement)
	c.forgetStorageRebindings(statement.Body)
}

func (c *checker) checkFor(statement *ast.ForStmt, ancestors []ast.Node) {
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	incoming := c.storageAliases
	c.storageAliases = maps.Clone(incoming)
	if statement.Cond != nil {
		c.walk(statement.Cond, ancestors)
	}
	// The first body entry precedes the post statement. A post rebind cannot
	// erase the protected owner that reaches that entry. Writes in the body
	// use the entry bindings and can miss an owner introduced only on a back edge.
	var continues map[*types.Var]storageBinding
	outer := c.loopContinues
	c.loopContinues = &continues
	c.checkBlock(statement.Body, ancestors)
	c.loopContinues = outer
	c.mergeStorageAliases(continues, ancestors)
	if statement.Post != nil {
		c.walkStorageStatement(statement.Post, ancestors)
	}
	exit := c.storageAliases
	c.storageAliases = incoming
	condition := c.pass.TypesInfo.Types[statement.Cond].Value
	if condition == nil || constant.BoolVal(condition) {
		c.mergeStorageAliases(exit, ancestors)
	}
	c.leaveStorageScope(statement)
}

func (c *checker) checkRange(statement *ast.RangeStmt, ancestors []ast.Node) {
	ancestors = append(ancestors, statement)
	var bindings [2]*types.Var
	for index, target := range [...]ast.Expr{statement.Key, statement.Value} {
		if target != nil {
			c.walk(target, ancestors)
			if identifier, ok := ast.Unparen(target).(*ast.Ident); ok {
				bindings[index] = c.localStorageVariable(identifier)
			}
		}
	}
	c.walk(statement.X, ancestors)
	incoming := c.storageAliases
	c.storageAliases = maps.Clone(incoming)
	if bindings[0] != nil || bindings[1] != nil {
		shape := operandUnderlying(c.pass.TypesInfo.TypeOf(statement.X))
		_, mapping := shape.(*types.Map)
		var sourceOwner *policy
		switch shape := shape.(type) {
		case *types.Map, *types.Slice:
			sourceOwner = c.storageBindingOwner(statement.X, ancestors)
		case *types.Array:
			sourceOwner = c.storageOwner(statement.X, ancestors)
		case *types.Pointer:
			if _, array := shape.Elem().Underlying().(*types.Array); array {
				sourceOwner = c.storageBindingOwner(statement.X, ancestors)
			}
		}
		for index, variable := range bindings {
			if variable == nil {
				continue
			}
			var owner *policy
			if mapping || index == 1 {
				owner = sourceOwner
			}
			c.setStorageAlias(variable, owner)
		}
	}
	var continues map[*types.Var]storageBinding
	outer := c.loopContinues
	c.loopContinues = &continues
	c.checkBlock(statement.Body, ancestors)
	c.loopContinues = outer
	c.leaveStorageScope(statement)
	bodyAliases := c.storageAliases
	c.storageAliases = incoming
	if !c.blockTerminates(statement.Body) {
		// The incoming owners can still reach later uses if the range is empty.
		c.mergeStorageAliases(bodyAliases, ancestors)
	}
	// The iteration that continues can be the last one.
	for variable := range continues {
		if scope := variable.Parent(); scope.Pos() >= statement.Pos() && scope.End() <= statement.End() {
			delete(continues, variable)
		}
	}
	c.mergeStorageAliases(continues, ancestors)
}

func (c *checker) checkIf(statement *ast.IfStmt, ancestors []ast.Node) {
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	c.walk(statement.Cond, ancestors)
	elseAliases := c.storageAliases
	c.storageAliases = maps.Clone(elseAliases)
	c.checkBlock(statement.Body, ancestors)
	thenAliases := c.storageAliases
	if c.blockTerminates(statement.Body) {
		thenAliases = nil
	}

	c.storageAliases = elseAliases
	if statement.Else != nil {
		c.walk(statement.Else, ancestors)
		if block, ok := statement.Else.(*ast.BlockStmt); ok && c.blockTerminates(block) {
			c.storageAliases = nil
		}
	}
	if condition := c.pass.TypesInfo.Types[statement.Cond].Value; condition != nil {
		if constant.BoolVal(condition) {
			c.storageAliases = thenAliases
		}
	} else if c.storageAliases == nil {
		c.storageAliases = thenAliases
	} else {
		c.mergeStorageAliases(thenAliases, ancestors)
	}
	c.leaveStorageScope(statement)
}

// Either reachable path can supply an owner. Prefer one whose policy
// restricts the enclosing function. A join retains one descriptor, so a
// later rebind of a different incoming descriptor can be missed.
func (c *checker) mergeStorageAliases(aliases map[*types.Var]storageBinding, ancestors []ast.Node) {
	var updates []storageUpdate
	for variable, binding := range aliases {
		prior := c.storageAliases[variable]
		if prior == binding {
			continue
		}
		owner, priorOwner := binding.policy(aliases), prior.policy(c.storageAliases)
		if prior == (storageBinding{}) || owner != nil && (priorOwner == nil || !c.approved(owner, ancestors) || c.approved(priorOwner, ancestors)) {
			updates = append(updates, storageUpdate{variable, binding})
		}
	}
	// Resolve descriptor owners against the incoming paths before joining either.
	for _, update := range updates {
		c.setStorageBinding(update.variable, update.binding)
	}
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
	for variable := range c.storageAliases {
		if variable.Parent() == scope {
			delete(c.storageAliases, variable)
		}
	}
}

func (c *checker) blockTerminates(block *ast.BlockStmt) bool {
	for _, v := range slices.Backward(block.List) {
		switch last := v.(type) {
		case *ast.EmptyStmt:
			continue
		case *ast.ReturnStmt:
			return true
		case *ast.BranchStmt:
			return last.Tok == token.CONTINUE
		case *ast.BlockStmt:
			return c.blockTerminates(last)
		case *ast.ExprStmt:
			if call, ok := ast.Unparen(last.X).(*ast.CallExpr); ok {
				builtin, ok := expressionObject(c.pass.TypesInfo, call.Fun).(*types.Builtin)
				return ok && builtin.Name() == "panic"
			}
		}
		return false
	}
	return false
}

func (c *checker) walkStorageStatement(statement ast.Stmt, ancestors []ast.Node) {
	c.walk(statement, ancestors)
	switch statement := statement.(type) {
	case *ast.AssignStmt:
		if statement.Tok == token.ASSIGN || statement.Tok == token.DEFINE {
			c.bindLocalStorage(len(statement.Lhs), func(index int) ast.Expr { return statement.Lhs[index] }, statement.Rhs, ancestors)
		}
	case *ast.ExprStmt:
		if call, ok := ast.Unparen(statement.X).(*ast.CallExpr); ok {
			c.applyStorageClosure(call, ancestors)
		}
	}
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
func (c *checker) closureRebind(literal *ast.FuncLit, ancestors []ast.Node) (*types.Var, *policy) {
	info := c.pass.TypesInfo
	var replaced *types.Var
	var owner *policy
	for _, statement := range literal.Body.List {
		assignment, ok := statement.(*ast.AssignStmt)
		if !ok || assignment.Tok != token.ASSIGN || len(assignment.Lhs) != 1 || len(assignment.Rhs) != 1 {
			return nil, nil
		}
		source := assignment.Rhs[0]
		switch target := ast.Unparen(assignment.Lhs[0]).(type) {
		case *ast.Ident:
			if replaced != nil {
				return nil, nil
			}
			replaced = c.localStorageVariable(target)
			if replaced == nil || replaced.Pos() >= literal.Pos() {
				return nil, nil
			}
			owner = c.storageBindingOwner(source, ancestors)
			if owner == nil && !c.freshStorageReplacement(source) {
				return nil, nil
			}
		case *ast.IndexExpr:
			if _, named := ast.Unparen(target.X).(*ast.Ident); !named || info.Types[target.Index].Value == nil || info.Types[source].Value == nil {
				return nil, nil
			}
		default:
			return nil, nil
		}
	}
	return replaced, owner
}

func (c *checker) freshStorageReplacement(value ast.Expr) bool {
	info := c.pass.TypesInfo
	if info.Types[value].IsNil() {
		return true
	}
	switch operandUnderlying(info.TypeOf(value)).(type) {
	case *types.Slice, *types.Map:
		switch expression := ast.Unparen(value).(type) {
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
func (c *checker) bindLocalStorage(count int, target func(int) ast.Expr, sources []ast.Expr, ancestors []ast.Node) {
	var updates []storageUpdate
	for index := range count {
		var variable *types.Var
		switch destination := ast.Unparen(target(index)).(type) {
		case *ast.Ident:
			variable = c.localStorageVariable(destination)
			if variable == nil && len(sources) == count {
				c.bindStorageClosure(destination, sources[index])
			}
		case *ast.StarExpr:
			variable = c.storageDescriptor(destination.X)
		}
		if variable == nil {
			continue
		}
		var source ast.Expr
		switch {
		case len(sources) == count:
			source = sources[index]
		case index == 0 && count == 2 && len(sources) == 1:
			// Take the storage owner from the container or interface when the
			// first result of a comma-ok operation carries mutable storage.
			switch operandUnderlying(variable.Type()).(type) {
			case *types.Pointer, *types.Slice, *types.Map, *types.Interface:
				switch expression := ast.Unparen(sources[0]).(type) {
				case *ast.IndexExpr:
					if _, mapping := operandUnderlying(c.pass.TypesInfo.TypeOf(expression.X)).(*types.Map); mapping {
						source = expression.X
					}
				case *ast.TypeAssertExpr:
					source = expression
				}
			}
		}
		var value storageBinding
		if _, pointer := operandUnderlying(variable.Type()).(*types.Pointer); pointer {
			value.descriptor = c.storageDescriptor(source)
		}
		if value.descriptor == nil {
			value.owner = c.storageBindingOwner(source, ancestors)
		}
		// An independent value can clear an owner queued for an earlier target.
		if value != (storageBinding{}) || c.storageAliases[variable] != (storageBinding{}) || len(updates) != 0 {
			updates = append(updates, storageUpdate{variable, value})
		}
	}
	// Simultaneous assignments take all their sources from the previous state.
	for _, update := range updates {
		c.setStorageBinding(update.variable, update.binding)
	}
}

func (c *checker) storageBindingOwner(source ast.Expr, ancestors []ast.Node) *policy {
	if source == nil {
		return nil
	}
	return c.storageOwner(c.mutableStorageBase(source), ancestors)
}

func (c *checker) storageOwner(base ast.Expr, ancestors []ast.Node) *policy {
	if base == nil {
		return nil
	}
	if owner := c.unapprovedOwner(base, ancestors); owner != nil {
		return owner
	}
	// Remember the owner even when this function has permission. A closure
	// using the binding will have its own permission check.
	return c.unapprovedOwner(base, nil)
}

func (c *checker) setStorageAlias(variable *types.Var, owner *policy) {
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

func (c *checker) storageDescriptor(value ast.Expr) *types.Var {
	switch value := c.withoutStorageWrappers(value).(type) {
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.ObjectOf(value).(*types.Var)
		return c.storageAliases[variable].descriptor
	case *ast.UnaryExpr:
		if value.Op == token.AND {
			return c.descriptorVariable(value.X)
		}
	}
	return nil
}

func (c *checker) descriptorVariable(value ast.Expr) *types.Var {
	if identifier, ok := ast.Unparen(value).(*ast.Ident); ok {
		if variable := c.localStorageVariable(identifier); variable != nil {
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

func (c *checker) localStorageVariable(identifier *ast.Ident) *types.Var {
	variable, ok := c.pass.TypesInfo.ObjectOf(identifier).(*types.Var)
	if !ok || identifier.Name == "_" || variable.Parent() == c.pass.Pkg.Scope() {
		return nil
	}
	switch operandUnderlying(variable.Type()).(type) {
	case *types.Pointer, *types.Slice, *types.Map, *types.Interface:
		return variable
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
			source = c.emptySpreadAppendSource(call)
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
