package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/types"
	"maps"
)

const wholeStorageCopy = -1

// A value copy inherits the owner of its reference-bearing fields or slots.
// Direct member stores override that owner. Copies and branches share the
// immutable binding until a local store changes it.
type copiedStorage struct {
	shape    types.Type
	owner    ownership
	members  map[int64]ownership
	repacked map[int64]*repackedSlice
}

func (s *copiedStorage) memberOwner(member int64) ownership {
	if owner, overridden := s.members[member]; overridden {
		return owner
	}
	return s.owner
}

func (s *copiedStorage) withMember(member int64, owner ownership) *copiedStorage {
	if s.memberOwner(member) == owner && s.repacked[member] == nil {
		return s
	}
	members := maps.Clone(s.members)
	if owner == s.owner {
		delete(members, member)
	} else {
		if members == nil {
			members = make(map[int64]ownership)
		}
		members[member] = owner
	}
	repacked := maps.Clone(s.repacked)
	delete(repacked, member)
	return &copiedStorage{shape: s.shape, owner: s.owner, members: members, repacked: repacked}
}

func (s *copiedStorage) withRepackedMember(member int64, slice *repackedSlice, owner ownership) *copiedStorage {
	replacement := s.withMember(member, owner)
	updated := *replacement
	if replacement == s {
		updated.repacked = maps.Clone(s.repacked)
	}
	if updated.repacked == nil {
		updated.repacked = make(map[int64]*repackedSlice)
	}
	updated.repacked[member] = slice
	return &updated
}

func (c *checker) fixedStorageIndex(access *ast.IndexExpr) (int64, bool) {
	if value := c.pass.TypesInfo.Types[access.Index].Value; value != nil && value.Kind() == constant.Int {
		return constant.Int64Val(value)
	}
	return 0, false
}

func (c *checker) copiedStorageSource(source ast.Expr, shape types.Type, ancestors []ast.Node) *copiedStorage {
	switch source := c.withoutStorageWrappers(source).(type) {
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.Uses[source].(*types.Var)
		return c.storageAliases[variable].copied
	case *ast.CompositeLit:
		if !containsMutableStorage(shape, make(map[types.Type]bool)) {
			return nil
		}
		copy := &copiedStorage{shape: shape}
		member := int64(0)
		for _, element := range source.Elts {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				switch shape := shape.(type) {
				case *types.Struct:
					for index := range shape.NumFields() {
						if shape.Field(index).Name() == pair.Key.(*ast.Ident).Name {
							member = int64(index)
							break
						}
					}
				case *types.Array:
					member, _ = constant.Int64Val(c.pass.TypesInfo.Types[pair.Key].Value)
				}
				element = pair.Value
			}
			if slice, owner := c.repackedSource(element, ancestors); slice != nil {
				copy = copy.withRepackedMember(member, slice, owner)
			} else if owner := c.storageBindingOwner(element, ancestors); owner.policy != nil {
				copy = copy.withMember(member, owner)
			}
			member++
		}
		if len(copy.members)+len(copy.repacked) != 0 {
			return copy
		}
	case *ast.SelectorExpr, *ast.IndexExpr, *ast.TypeAssertExpr:
		if containsMutableStorage(shape, make(map[types.Type]bool)) {
			if owner := c.storageOwner(source, ancestors); owner.policy != nil {
				return &copiedStorage{shape: shape, owner: owner}
			}
		}
	}
	return nil
}

func (c *checker) copiedStorageOwner(copy *copiedStorage, member int64, ancestors []ast.Node) ownership {
	if member >= 0 || len(copy.members)+len(copy.repacked) == 0 {
		if owner := copy.memberOwner(member); owner.policy != nil && !c.approved(owner.policy, ancestors) {
			return owner
		}
		if slice := copy.repacked[member]; slice != nil {
			return c.repackedAccessOwner(slice, nil, ancestors)
		}
		return ownership{}
	}
	switch shape := copy.shape.(type) {
	case *types.Struct:
		cache := make(map[types.Type]bool)
		for index := range shape.NumFields() {
			if owner := c.copiedStorageOwner(copy, int64(index), ancestors); owner.policy != nil &&
				containsMutableStorage(shape.Field(index).Type(), cache) {
				return owner
			}
		}
	case *types.Array:
		if int64(len(copy.members)) < shape.Len() && copy.owner.policy != nil && !c.approved(copy.owner.policy, ancestors) {
			return copy.owner
		}
		// Unmodified slots all have the default owner, even for large arrays.
		// Choose a stable member among the sparse overrides.
		first := shape.Len()
		var owner ownership
		for index, candidate := range copy.members {
			if index < first && candidate.policy != nil && !c.approved(candidate.policy, ancestors) {
				first, owner = index, candidate
			}
		}
		if owner.policy == nil {
			for member := range copy.repacked {
				if candidate := c.copiedStorageOwner(copy, member, ancestors); candidate.policy != nil && member < first {
					first, owner = member, candidate
				}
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
	if first.owner == second.owner &&
		maps.Equal(first.members, second.members) && maps.Equal(first.repacked, second.repacked) {
		return first
	}
	merged := &copiedStorage{shape: first.shape, owner: c.joinOwnership(first.owner, second.owner, ancestors)}
	if len(first.members)+len(second.members) != 0 {
		merged.members = make(map[int64]ownership)
		for _, members := range []map[int64]ownership{first.members, second.members} {
			for member := range members {
				left, right := first.memberOwner(member), second.memberOwner(member)
				if owner := c.joinOwnership(left, right, ancestors); owner != merged.owner {
					merged.members[member] = owner
				}
			}
		}
	}
	if len(first.repacked)+len(second.repacked) != 0 {
		merged.repacked = make(map[int64]*repackedSlice)
		for member, left := range first.repacked {
			merged.repacked[member] = c.mergeRepackedSlices(left, second.repacked[member], ancestors, joined)
		}
		for member, right := range second.repacked {
			if first.repacked[member] == nil {
				merged.repacked[member] = c.mergeRepackedSlices(nil, right, ancestors, joined)
			}
		}
	}
	return merged
}

func (c *checker) copiedMemberAssignment(target ast.Expr) (*types.Var, int64) {
	var base ast.Expr
	switch target := target.(type) {
	case *ast.SelectorExpr:
		selection := c.pass.TypesInfo.Selections[target]
		if selection == nil || selection.Indirect() || len(selection.Index()) != 1 {
			return nil, wholeStorageCopy
		}
		base = target.X
	case *ast.IndexExpr:
		base = target.X
	}
	if identifier, ok := ast.Unparen(base).(*ast.Ident); ok {
		if variable := c.localStorageVariable(identifier, true); variable != nil {
			if copy := c.storageAliases[variable].copied; copy != nil {
				return variable, c.copiedMember(copy.shape, target)
			}
			shape := operandUnderlying(variable.Type())
			switch shape.(type) {
			case *types.Array, *types.Struct:
				if c.policy(variable.Type()) == nil {
					return variable, c.copiedMember(shape, target)
				}
			}
		}
	}
	return nil, wholeStorageCopy
}

// The access closest to the copy selects its member. For an array, tracking a
// replacement requires a fixed slot.
func (c *checker) copiedMember(shape types.Type, access ast.Expr) int64 {
	switch access := access.(type) {
	case *ast.SelectorExpr:
		return int64(c.pass.TypesInfo.Selections[access].Index()[0])
	case *ast.IndexExpr:
		if _, array := shape.(*types.Array); array {
			if index, fixed := c.fixedStorageIndex(access); fixed {
				return index
			}
		}
	}
	return wholeStorageCopy
}
