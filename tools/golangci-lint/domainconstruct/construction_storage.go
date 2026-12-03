package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"slices"
)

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
	incoming := c.storageAliases
	c.storageAliases = maps.Clone(incoming)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	// The initializer runs once. The repeated statements can carry only
	// unchanged bindings without a loop join.
	// A post statement can obscure an owner that still exists on first entry.
	// A loop join would need to keep the first-entry and back-edge states.
	c.forgetStorageRebindings(statement.Body)
	if statement.Post != nil {
		c.forgetStorageRebindings(statement.Post)
	}
	if statement.Cond != nil {
		c.walk(statement.Cond, ancestors)
	}
	if statement.Post != nil {
		c.walk(statement.Post, ancestors)
	}
	c.checkBlock(statement.Body, ancestors)
	c.storageAliases = incoming
	c.forgetStorageRebindings(statement)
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
	c.checkBlock(statement.Body, ancestors)
	c.leaveStorageScope(statement)
	bodyAliases := c.storageAliases
	c.storageAliases = incoming
	if !c.blockTerminates(statement.Body) {
		// The incoming owners can still reach later uses if the range is empty.
		// A continue can carry a new owner to the next iteration or to the
		// exit. Preserving it requires recording bindings on that edge.
		c.mergeStorageAliases(bodyAliases, ancestors)
	}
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
// restricts the enclosing function.
func (c *checker) mergeStorageAliases(aliases map[*types.Var]*policy, ancestors []ast.Node) {
	for variable, owner := range aliases {
		prior := c.storageAliases[variable]
		if prior == nil || prior != owner && (!c.approved(owner, ancestors) || c.approved(prior, ancestors)) {
			c.setStorageAlias(variable, owner)
		}
	}
}

// Check the body using bindings at the literal, including writes before a
// rebind. Creating the closure leaves the surrounding bindings in place.
// A captured descriptor can change before invocation. For a resolved call,
// checking at the call site could use the current binding.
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

// Bindings retain an owner at assignment time. A pointer to a local slice or
// map descriptor can observe a later rebind. Resolving the descriptor at the
// dereference would recover any protected owner introduced by that rebind.
func (c *checker) bindLocalStorage(count int, target func(int) ast.Expr, sources []ast.Expr, ancestors []ast.Node) {
	type binding struct {
		variable *types.Var
		owner    *policy
	}
	var updates []binding
	for index := range count {
		identifier, ok := ast.Unparen(target(index)).(*ast.Ident)
		if !ok {
			continue
		}
		variable := c.localStorageVariable(identifier)
		if variable == nil {
			if len(sources) == count {
				c.bindStorageClosure(identifier, sources[index])
			}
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
		owner := c.storageBindingOwner(source, ancestors)
		// An independent value can clear an owner queued for an earlier target.
		if owner != nil || c.storageAliases[variable] != nil || len(updates) != 0 {
			updates = append(updates, binding{variable, owner})
		}
	}
	// Simultaneous assignments take all their sources from the previous state.
	for _, update := range updates {
		c.setStorageAlias(update.variable, update.owner)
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
	if owner == nil {
		delete(c.storageAliases, variable)
		return
	}
	if c.storageAliases == nil {
		c.storageAliases = make(map[*types.Var]*policy)
	}
	c.storageAliases[variable] = owner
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

// Pointer conversions and conversions between matching slice or map shapes
// retain the same storage.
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
	case *types.Slice, *types.Map:
		if types.IdenticalIgnoreTags(source, target) {
			return call.Args[0]
		}
	}
	return nil
}
