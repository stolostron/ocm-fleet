package domainconstruct

import (
	"go/ast"
	"go/types"
)

func (c *checker) mapRangeValueReach(source ast.Expr) storageReach {
	switch value := c.withoutStorageWrappers(source).(type) {
	case *ast.CompositeLit:
		return c.literalMapValueReach(value)
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.ObjectOf(value).(*types.Var)
		if reach := c.storageAliases[variable].mapValues; reach != storageLocal {
			return reach
		}
	}
	return c.borrowedStorage(source)
}

func (c *checker) literalMapValueReach(literal *ast.CompositeLit) storageReach {
	var reach storageReach
	for index, element := range literal.Elts {
		value := element.(*ast.KeyValueExpr).Value
		incoming := c.borrowedStorage(value)
		if index == 0 {
			reach = incoming
		} else {
			reach = joinStorageReach(reach, incoming)
		}
	}
	return reach
}

// Capture the literal's value bindings when the local map is only observed.
// A use that can replace or publish entries ends this literal-based proof.
func (c *checker) readOnlyRangeMap(variable *types.Var) bool {
	if c.readOnlyRangeMaps == nil {
		reads := make(map[*ast.Ident]bool)
		for _, file := range c.pass.Files {
			ast.Inspect(file, func(node ast.Node) bool {
				var source ast.Expr
				switch node := node.(type) {
				case *ast.RangeStmt:
					source = node.X
				case *ast.CallExpr:
					if builtin, ok := expressionObject(c.pass.TypesInfo, node.Fun).(*types.Builtin); ok &&
						builtin.Name() == "len" && len(node.Args) == 1 {
						source = node.Args[0]
					}
				}
				if name, ok := c.withoutStorageWrappers(source).(*ast.Ident); ok {
					reads[name] = true
				}
				return true
			})
		}
		c.readOnlyRangeMaps = make(map[*types.Var]bool)
		for name, object := range c.pass.TypesInfo.Uses {
			if variable, ok := object.(*types.Var); ok {
				if previous, visited := c.readOnlyRangeMaps[variable]; !visited || previous {
					c.readOnlyRangeMaps[variable] = reads[name]
				}
			}
		}
	}
	return c.readOnlyRangeMaps[variable]
}
