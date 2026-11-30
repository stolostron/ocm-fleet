package domainconstruct

import (
	"go/ast"
	"go/token"
	"go/types"
	"maps"
)

// Check straight-line alias bindings and retain them on entry to a bare block
// or if branch. Keep an outer binding when it survives the scope unchanged.
func (c *checker) checkBlock(block *ast.BlockStmt, ancestors []ast.Node) {
	outer := c.storageAliases
	c.storageAliases = maps.Clone(outer)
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
			clear(c.storageAliases)
		}
		c.walkStorageStatement(statement, ancestors)
	}
	retainUnchangedAliases(outer, c.storageAliases)
	c.storageAliases = outer
}

func (c *checker) checkIf(statement *ast.IfStmt, ancestors []ast.Node) {
	outer := c.storageAliases
	c.storageAliases = maps.Clone(outer)
	ancestors = append(ancestors, statement)
	if statement.Init != nil {
		c.walkStorageStatement(statement.Init, ancestors)
	}
	c.walk(statement.Cond, ancestors)
	elseAliases := c.storageAliases
	c.storageAliases = maps.Clone(elseAliases)
	c.checkBlock(statement.Body, ancestors)
	retainUnchangedAliases(outer, c.storageAliases)

	c.storageAliases = elseAliases
	if statement.Else != nil {
		c.walk(statement.Else, ancestors)
	}
	retainUnchangedAliases(outer, c.storageAliases)
	c.storageAliases = outer
}

// A closure may execute after an outer binding changes. Check its body with
// fresh bindings, and invalidate only outer descriptors the closure can replace.
func (c *checker) checkClosure(literal *ast.FuncLit, ancestors []ast.Node) {
	outer := c.storageAliases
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
	c.storageAliases = nil
	ancestors = append(ancestors, literal)
	c.walk(literal.Type, ancestors)
	c.walk(literal.Body, ancestors)
	c.storageAliases = outer
}

func retainUnchangedAliases(outer, remaining map[*types.Var]*policy) {
	for variable, owner := range outer {
		if remaining[variable] != owner {
			delete(outer, variable)
		}
	}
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
		var owner *policy
		if len(sources) == count {
			if base := c.mutableStorageBase(sources[index]); base != nil {
				owner = c.unapprovedOwner(base, ancestors)
			}
		}
		if owner != nil || c.storageAliases[variable] != nil {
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
	case *types.Slice, *types.Map:
		return variable
	}
	return nil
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
