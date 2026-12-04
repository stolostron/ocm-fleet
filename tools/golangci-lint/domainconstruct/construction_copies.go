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
	shape   types.Type
	owner   *policy
	members map[int64]*policy
}

func (s *copiedStorage) memberOwner(member int64) *policy {
	if owner, overridden := s.members[member]; overridden {
		return owner
	}
	return s.owner
}

func (s *copiedStorage) withMember(member int64, owner *policy) *copiedStorage {
	if s.memberOwner(member) == owner {
		return s
	}
	members := maps.Clone(s.members)
	if owner == s.owner {
		delete(members, member)
	} else {
		if members == nil {
			members = make(map[int64]*policy)
		}
		members[member] = owner
	}
	return &copiedStorage{shape: s.shape, owner: s.owner, members: members}
}

func (c *checker) copiedStorageSource(source ast.Expr, shape types.Type, ancestors []ast.Node) *copiedStorage {
	switch source := c.withoutStorageWrappers(source).(type) {
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.Uses[source].(*types.Var)
		return c.storageAliases[variable].copied
	case *ast.TypeAssertExpr:
		if owner := c.storageOwner(c.boxedStorageBase(source.X), ancestors); owner != nil &&
			containsMutableStorage(shape, make(map[types.Type]bool)) {
			return &copiedStorage{shape: shape, owner: owner}
		}
	}
	return nil
}

func (c *checker) copiedStorageOwner(copy *copiedStorage, member int64, ancestors []ast.Node) *policy {
	if member >= 0 || len(copy.members) == 0 {
		if owner := copy.memberOwner(member); owner != nil && !c.approved(owner, ancestors) {
			return owner
		}
		return nil
	}
	switch shape := copy.shape.(type) {
	case *types.Struct:
		cache := make(map[types.Type]bool)
		for index := range shape.NumFields() {
			if owner := copy.memberOwner(int64(index)); owner != nil && !c.approved(owner, ancestors) &&
				containsMutableStorage(shape.Field(index).Type(), cache) {
				return owner
			}
		}
	case *types.Array:
		if int64(len(copy.members)) < shape.Len() && copy.owner != nil && !c.approved(copy.owner, ancestors) {
			return copy.owner
		}
		// Unmodified slots all have the default owner, even for large arrays.
		// Choose a stable member among the sparse overrides.
		first := shape.Len()
		var owner *policy
		for index, candidate := range copy.members {
			if index < first && candidate != nil && !c.approved(candidate, ancestors) {
				first, owner = index, candidate
			}
		}
		return owner
	}
	return nil
}

func (c *checker) mergeCopiedStorage(first, second *copiedStorage, ancestors []ast.Node) *copiedStorage {
	if first == nil {
		return second
	}
	if second == nil || first == second || first.owner == second.owner && maps.Equal(first.members, second.members) {
		return first
	}
	merged := &copiedStorage{shape: first.shape, owner: c.preferredStorageOwner(first.owner, second.owner, ancestors)}
	if len(first.members) != 0 || len(second.members) != 0 {
		merged.members = make(map[int64]*policy)
		for _, members := range [...]map[int64]*policy{first.members, second.members} {
			for member := range members {
				if owner := c.preferredStorageOwner(first.memberOwner(member), second.memberOwner(member), ancestors); owner != merged.owner {
					merged.members[member] = owner
				}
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
		variable, _ := c.pass.TypesInfo.Uses[identifier].(*types.Var)
		if copy := c.storageAliases[variable].copied; copy != nil {
			return variable, c.copiedMember(copy, target)
		}
	}
	return nil, wholeStorageCopy
}

// The access closest to the copy selects its member. For an array, tracking a
// replacement requires a fixed slot.
func (c *checker) copiedMember(copy *copiedStorage, access ast.Expr) int64 {
	switch access := access.(type) {
	case *ast.SelectorExpr:
		return int64(c.pass.TypesInfo.Selections[access].Index()[0])
	case *ast.IndexExpr:
		if _, array := copy.shape.(*types.Array); array {
			if value := c.pass.TypesInfo.Types[access.Index].Value; value != nil {
				if index, ok := constant.Int64Val(value); ok {
					return index
				}
			}
		}
	}
	return wholeStorageCopy
}
