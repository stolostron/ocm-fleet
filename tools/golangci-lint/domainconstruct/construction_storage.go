package domainconstruct

import (
	"go/ast"
	"go/token"
	"go/types"
	"maps"
)

// Check bindings in source order. A nested block can rebind outer variables.
func (c *checker) checkBlock(block *ast.BlockStmt, ancestors []ast.Node) {
	ancestors = append(ancestors, block)
	for _, statement := range block.List {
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
		case *ast.AssignStmt, *ast.ExprStmt, *ast.IncDecStmt, *ast.EmptyStmt,
			*ast.ReturnStmt, *ast.SendStmt, *ast.DeferStmt, *ast.GoStmt,
			*ast.BlockStmt, *ast.IfStmt:
		default:
			// Loops, switches, and branches outside an if have no local join.
			clear(c.storageAliases)
			c.walk(statement, ancestors)
			clear(c.storageAliases)
			continue
		}
		c.walkStorageStatement(statement, ancestors)
	}
	c.leaveStorageScope(block)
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
	if endsWithReturn(statement.Body) {
		thenAliases = nil
	}

	c.storageAliases = elseAliases
	if statement.Else != nil {
		c.walk(statement.Else, ancestors)
		if block, ok := statement.Else.(*ast.BlockStmt); ok && endsWithReturn(block) {
			c.storageAliases = nil
		}
	}
	// Each binding already identifies an unapproved owner. One such owner
	// suffices for a diagnostic when either branch can reach it.
	if c.storageAliases == nil {
		c.storageAliases = thenAliases
	} else {
		maps.Copy(c.storageAliases, thenAliases)
	}
	c.leaveStorageScope(statement)
}

// Check the body using bindings at the literal, including writes before a
// rebind. The closure can also invalidate outer descriptors it can replace.
func (c *checker) checkClosure(literal *ast.FuncLit, ancestors []ast.Node) {
	outer := c.storageAliases
	c.storageAliases = maps.Clone(outer)
	forget := func(expr ast.Expr) {
		if name, ok := ast.Unparen(expr).(*ast.Ident); ok {
			delete(outer, c.localStorageVariable(name))
		}
	}
	for node := range ast.Preorder(literal.Body) {
		switch n := node.(type) {
		case *ast.AssignStmt:
			for _, target := range n.Lhs {
				forget(target)
			}
		case *ast.RangeStmt:
			forget(n.Key)
			forget(n.Value)
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				forget(n.X)
			}
		}
	}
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

func endsWithReturn(block *ast.BlockStmt) bool {
	if len(block.List) == 0 {
		return false
	}
	_, returns := block.List[len(block.List)-1].(*ast.ReturnStmt)
	return returns
}

func (c *checker) walkStorageStatement(statement ast.Stmt, ancestors []ast.Node) {
	c.walk(statement, ancestors)
	if assignment, ok := statement.(*ast.AssignStmt); ok && (assignment.Tok == token.ASSIGN || assignment.Tok == token.DEFINE) {
		c.bindLocalStorage(len(assignment.Lhs), func(index int) ast.Expr { return assignment.Lhs[index] }, assignment.Rhs, ancestors)
	}
}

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
			continue
		}
		var source ast.Expr
		switch {
		case len(sources) == count:
			source = sources[index]
		case index == 0 && count == 2 && len(sources) == 1:
			// A comma-ok lookup's type is a tuple. Its first result can still
			// share the storage of a slice or map held by the outer map.
			if lookup, ok := ast.Unparen(sources[0]).(*ast.IndexExpr); ok {
				if _, mapping := operandUnderlying(c.pass.TypesInfo.TypeOf(lookup.X)).(*types.Map); mapping {
					switch operandUnderlying(variable.Type()).(type) {
					case *types.Slice, *types.Map:
						source = lookup.X
					}
				}
			}
		}
		var owner *policy
		if source != nil {
			if base := c.mutableStorageBase(source); base != nil {
				owner = c.unapprovedOwner(base, ancestors)
			}
		}
		// An independent value can clear an owner queued for an earlier target.
		if owner != nil || c.storageAliases[variable] != nil || len(updates) != 0 {
			updates = append(updates, binding{variable, owner})
		}
	}
	// Simultaneous assignments take all their sources from the previous state.
	for _, update := range updates {
		if update.owner == nil {
			delete(c.storageAliases, update.variable)
			continue
		}
		if c.storageAliases == nil {
			c.storageAliases = make(map[*types.Var]*policy)
		}
		c.storageAliases[update.variable] = update.owner
	}
}

func (c *checker) localStorageVariable(identifier *ast.Ident) *types.Var {
	variable, ok := c.pass.TypesInfo.ObjectOf(identifier).(*types.Var)
	if !ok || identifier.Name == "_" || variable.Parent() == c.pass.Pkg.Scope() {
		return nil
	}
	switch operandUnderlying(variable.Type()).(type) {
	case *types.Slice, *types.Map, *types.Interface:
		return variable
	}
	return nil
}

func (c *checker) withoutStorageConversions(value ast.Expr) ast.Expr {
	for {
		value = ast.Unparen(value)
		call, ok := value.(*ast.CallExpr)
		if !ok {
			return value
		}
		source := c.storageConversionSource(call)
		if source == nil {
			return value
		}
		value = source
	}
}

// A conversion between slice types or map types preserves the storage.
func (c *checker) storageConversionSource(call *ast.CallExpr) ast.Expr {
	info := c.pass.TypesInfo
	if len(call.Args) != 1 || !info.Types[call.Fun].IsType() {
		return nil
	}
	source := operandUnderlying(info.TypeOf(call.Args[0]))
	switch source.(type) {
	case *types.Slice, *types.Map:
		if types.IdenticalIgnoreTags(source, operandUnderlying(info.TypeOf(call))) {
			return call.Args[0]
		}
	}
	return nil
}
