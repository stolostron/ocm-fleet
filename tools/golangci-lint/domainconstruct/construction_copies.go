package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/types"
	"maps"
)

// A shallow copy retains each reference-bearing member's binding. The default
// accounts for a copy out of protected or caller-owned storage. Explicit
// members override it, including with independent storage.
type copiedStorage struct {
	shape   types.Type
	initial storageBinding
	members map[int64]storageBinding
}

func (s *copiedStorage) member(index int64) storageBinding {
	if value, overridden := s.members[index]; overridden {
		return value
	}
	return s.initial
}

func (s *copiedStorage) withMember(index int64, value storageBinding) *copiedStorage {
	if s.member(index) == value {
		return s
	}
	members := maps.Clone(s.members)
	if value == s.initial {
		delete(members, index)
	} else {
		if members == nil {
			members = make(map[int64]storageBinding)
		}
		members[index] = value
	}
	return &copiedStorage{shape: s.shape, initial: s.initial, members: members}
}

func (c *checker) copiedStorageSource(source ast.Expr, shape types.Type, ancestors []ast.Node) *copiedStorage {
	switch source := c.withoutStorageWrappers(source).(type) {
	case *ast.CompositeLit:
		if !referenceBearingValue(shape) {
			return nil
		}
		copy := &copiedStorage{shape: shape}
		index := int64(0)
		for _, element := range source.Elts {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				switch shape := shape.(type) {
				case *types.Struct:
					field := expressionObject(c.pass.TypesInfo, pair.Key)
					for position := range shape.NumFields() {
						if shape.Field(position) == field {
							index = int64(position)
							break
						}
					}
				case *types.Array:
					index, _ = constant.Int64Val(c.pass.TypesInfo.Types[pair.Key].Value)
				}
				element = pair.Value
			}
			if t := c.pass.TypesInfo.TypeOf(element); t != nil && referenceBearingValue(t) {
				copy = copy.withMember(index, c.memberStorageReplacement(element, ancestors))
			}
			index++
		}
		if len(copy.members) != 0 {
			return copy
		}
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.ObjectOf(source).(*types.Var)
		binding := c.storageAliases[variable]
		if binding.copied != nil {
			return binding.copied
		}
		if binding.borrowed != storageLocal {
			return &copiedStorage{shape: shape, initial: storageBinding{borrowed: binding.borrowed}}
		}
	case *ast.SelectorExpr, *ast.IndexExpr, *ast.TypeAssertExpr:
		if !referenceBearingValue(shape) {
			return nil
		}
		if binding, ok := c.projectedCopiedMember(source); ok && binding.copied != nil {
			return binding.copied
		}
		initial := storageBinding{owner: c.storageOwner(source, ancestors), borrowed: c.borrowedStorage(source)}
		if initial != (storageBinding{}) {
			return &copiedStorage{shape: shape, initial: initial}
		}
	}
	return nil
}

func (c *checker) copiedStorageOwner(copy *copiedStorage, ancestors []ast.Node) ownership {
	if len(copy.members) == 0 {
		return c.bindingOwner(copy.initial, ancestors)
	}
	switch shape := copy.shape.(type) {
	case *types.Struct:
		for index := range shape.NumFields() {
			if referenceBearingValue(shape.Field(index).Type()) {
				if owner := c.bindingOwner(copy.member(int64(index)), ancestors); owner.policy != nil {
					return owner
				}
			}
		}
	case *types.Array:
		if int64(len(copy.members)) < shape.Len() {
			if owner := c.bindingOwner(copy.initial, ancestors); owner.policy != nil {
				return owner
			}
		}
		first := shape.Len()
		var owner ownership
		for index, binding := range copy.members {
			if candidate := c.bindingOwner(binding, ancestors); index < first && candidate.policy != nil {
				first, owner = index, candidate
			}
		}
		return owner
	}
	return ownership{}
}

func (c *checker) mergeCopiedStorage(first, second *copiedStorage, ancestors []ast.Node, joined *sliceJoins) *copiedStorage {
	if first == second {
		return first
	}
	if first == nil {
		first = &copiedStorage{shape: second.shape}
	}
	if second == nil {
		second = &copiedStorage{shape: first.shape}
	}
	if first.initial == second.initial && maps.Equal(first.members, second.members) {
		return first
	}
	merged := &copiedStorage{shape: first.shape, initial: c.mergeStorageBinding(first.initial, second.initial, ancestors, joined)}
	if len(first.members)+len(second.members) != 0 {
		merged.members = make(map[int64]storageBinding)
		for _, members := range []map[int64]storageBinding{first.members, second.members} {
			for index := range members {
				value := c.mergeStorageBinding(first.member(index), second.member(index), ancestors, joined)
				if value != merged.initial {
					merged.members[index] = value
				}
			}
		}
	}
	return merged
}

// Track value selections from local structs and fixed array slots. A
// selection that dereferences a pointer uses the ordinary reference walk.
func (c *checker) projectedCopiedMember(value ast.Expr) (storageBinding, bool) {
	target, ok := c.copiedLocation(value)
	if !ok {
		return storageBinding{}, false
	}
	root := c.storageAliases[target.variable]
	if root.copied == nil {
		return storageBinding{}, false
	}
	return c.descriptorStorage(target), true
}

func (c *checker) copiedLocation(value ast.Expr) (descriptorTarget, bool) {
	var target descriptorTarget
	for base, index := c.valueMember(value); base != nil; base, index = c.valueMember(base) {
		if c.policy(c.pass.TypesInfo.TypeOf(base)) != nil {
			break // Keep construction permission checks on enrolled representations.
		}
		target.path = append(target.path, index)
		if identifier, ok := ast.Unparen(base).(*ast.Ident); ok {
			variable := c.localStorageVariable(identifier, true)
			if variable == nil {
				break
			}
			target.variable = variable
			// Member paths are stored leaf-first to keep traversal iterative.
			return target, true
		}
	}
	return descriptorTarget{}, false
}

func (c *checker) valueMember(value ast.Expr) (ast.Expr, int64) {
	switch value := c.withoutStorageWrappers(value).(type) {
	case *ast.SelectorExpr:
		selection := c.pass.TypesInfo.Selections[value]
		if selection != nil && selection.Kind() == types.FieldVal && !selection.Indirect() && len(selection.Index()) == 1 {
			return value.X, int64(selection.Index()[0])
		}
	case *ast.IndexExpr:
		if _, array := operandUnderlying(c.pass.TypesInfo.TypeOf(value.X)).(*types.Array); array {
			if index, fixed := c.fixedStorageIndex(value); fixed {
				return value.X, index
			}
		}
	}
	return nil, 0
}

func (c *checker) fixedStorageIndex(access *ast.IndexExpr) (int64, bool) {
	if value := c.pass.TypesInfo.Types[access.Index].Value; value != nil && value.Kind() == constant.Int {
		return constant.Int64Val(value)
	}
	return 0, false
}

func memberType(shape types.Type, index int64) types.Type {
	switch shape := operandUnderlying(shape).(type) {
	case *types.Struct:
		return shape.Field(int(index)).Type()
	case *types.Array:
		return shape.Elem()
	}
	return nil
}
