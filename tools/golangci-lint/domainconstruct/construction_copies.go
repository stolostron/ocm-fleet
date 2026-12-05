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
	owner    *policy
	members  map[int64]*policy
	repacked map[int64]map[int64]*policy
}

func (s *copiedStorage) memberOwner(member int64) *policy {
	if owner, overridden := s.members[member]; overridden {
		return owner
	}
	return s.owner
}

func (s *copiedStorage) withMember(member int64, owner *policy) *copiedStorage {
	if s.memberOwner(member) == owner && s.repacked[member] == nil {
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
	repacked := maps.Clone(s.repacked)
	delete(repacked, member)
	return &copiedStorage{shape: s.shape, owner: s.owner, members: members, repacked: repacked}
}

func (s *copiedStorage) withRepackedMember(member int64, slots map[int64]*policy) *copiedStorage {
	updated := *s.withMember(member, nil)
	updated.repacked = maps.Clone(updated.repacked)
	if updated.repacked == nil {
		updated.repacked = make(map[int64]map[int64]*policy)
	}
	updated.repacked[member] = slots
	return &updated
}

func (c *checker) repackedSlots(value ast.Expr, ancestors []ast.Node) map[int64]*policy {
	literal, ok := ast.Unparen(value).(*ast.CompositeLit)
	if !ok {
		return nil
	}
	slice, ok := operandUnderlying(c.pass.TypesInfo.TypeOf(literal)).(*types.Slice)
	if !ok || !containsMutableStorage(slice.Elem(), make(map[types.Type]bool)) {
		return nil
	}
	var slots map[int64]*policy
	index := int64(0)
	for _, element := range literal.Elts {
		if keyed, ok := element.(*ast.KeyValueExpr); ok {
			var known bool
			index, known = constant.Int64Val(c.pass.TypesInfo.Types[keyed.Key].Value)
			if !known {
				return nil
			}
			element = keyed.Value
		}
		if owner := c.storageBindingOwner(element, ancestors); owner != nil {
			if slots == nil {
				slots = make(map[int64]*policy)
			}
			slots[index] = owner
		}
		index++
	}
	return slots
}

func (c *checker) repackedOwner(slots map[int64]*policy, ancestors []ast.Node) *policy {
	var owner *policy
	var first int64
	for index, candidate := range slots {
		if candidate != nil && !c.approved(candidate, ancestors) && (owner == nil || index < first) {
			first, owner = index, candidate
		}
	}
	return owner
}

// A fresh outer slice shares only references retained in its elements.
func (c *checker) repackedAccessOwner(slots map[int64]*policy, member, access, addressTarget ast.Expr, ancestors []ast.Node) *policy {
	var selected ast.Expr
	for access != nil && ast.Unparen(access) != member {
		selected = ast.Unparen(access)
		switch expression := selected.(type) {
		case *ast.SelectorExpr:
			access = expression.X
		case *ast.IndexExpr:
			access = expression.X
		case *ast.StarExpr:
			access = expression.X
		case *ast.SliceExpr:
			access = expression.X
		default:
			access = nil
		}
	}
	if indexed, ok := selected.(*ast.IndexExpr); ok && ast.Unparen(indexed.X) == member {
		if indexed == ast.Unparen(addressTarget) {
			return nil // This write replaces a slot of the fresh outer slice.
		}
		if index, fixed := c.fixedStorageIndex(indexed); fixed {
			if owner := slots[index]; owner != nil && !c.approved(owner, ancestors) {
				return owner
			}
			return nil
		}
	}
	return c.repackedOwner(slots, ancestors)
}

func (c *checker) fixedStorageIndex(access *ast.IndexExpr) (int64, bool) {
	if value := c.pass.TypesInfo.Types[access.Index].Value; value != nil {
		return constant.Int64Val(value)
	}
	return 0, false
}

func (c *checker) copiedStorageSource(source ast.Expr, shape types.Type, ancestors []ast.Node) *copiedStorage {
	switch source := c.withoutStorageWrappers(source).(type) {
	case *ast.Ident:
		variable, _ := c.pass.TypesInfo.Uses[source].(*types.Var)
		return c.storageAliases[variable].copied
	case *ast.SelectorExpr, *ast.IndexExpr, *ast.TypeAssertExpr:
		if containsMutableStorage(shape, make(map[types.Type]bool)) {
			if owner := c.storageOwner(source, ancestors); owner != nil {
				return &copiedStorage{shape: shape, owner: owner}
			}
		}
	}
	return nil
}

func (c *checker) copiedStorageOwner(copy *copiedStorage, member int64, ancestors []ast.Node) *policy {
	if member >= 0 || len(copy.members)+len(copy.repacked) == 0 {
		if owner := copy.memberOwner(member); owner != nil && !c.approved(owner, ancestors) {
			return owner
		}
		return c.repackedOwner(copy.repacked[member], ancestors)
	}
	switch shape := copy.shape.(type) {
	case *types.Struct:
		cache := make(map[types.Type]bool)
		for index := range shape.NumFields() {
			if owner := c.copiedStorageOwner(copy, int64(index), ancestors); owner != nil &&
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
		if owner == nil {
			for member := range copy.repacked {
				if candidate := c.copiedStorageOwner(copy, member, ancestors); candidate != nil && member < first {
					first, owner = member, candidate
				}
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
	if second == nil || first == second || first.owner == second.owner &&
		maps.Equal(first.members, second.members) && maps.EqualFunc(first.repacked, second.repacked, maps.Equal[map[int64]*policy]) {
		return first
	}
	merged := &copiedStorage{shape: first.shape, owner: c.preferredStorageOwner(first.owner, second.owner, ancestors)}
	if len(first.members)+len(second.members) != 0 {
		merged.members = make(map[int64]*policy)
		for _, members := range []map[int64]*policy{first.members, second.members} {
			for member := range members {
				left, right := c.copiedStorageOwner(first, member, nil), c.copiedStorageOwner(second, member, nil)
				if owner := c.preferredStorageOwner(left, right, ancestors); owner != merged.owner {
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
			if index, fixed := c.fixedStorageIndex(access); fixed {
				return index
			}
		}
	}
	return wholeStorageCopy
}
