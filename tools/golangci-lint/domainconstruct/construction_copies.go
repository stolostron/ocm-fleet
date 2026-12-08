package domainconstruct

import (
	"go/ast"
	"go/constant"
	"go/types"
	"maps"
	"slices"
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
	if source == nil || timestampValue(c.pass.TypesInfo.TypeOf(source)) {
		return nil
	}
	switch source := c.withoutStorageWrappers(source).(type) {
	case *ast.CompositeLit:
		if !ownershipBearingValue(shape) {
			return nil
		}
		copy := &copiedStorage{shape: shape}
		literalShape := compositeShape(c.pass.TypesInfo.TypeOf(source))
		index := int64(0)
		for _, element := range source.Elts {
			if pair, ok := element.(*ast.KeyValueExpr); ok {
				// The key names a field on the literal, including when the
				// expression was unwrapped from a shallow struct conversion.
				switch shape := literalShape.(type) {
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
			if t := c.pass.TypesInfo.TypeOf(element); t != nil && ownershipBearingValue(t) {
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
		if !ownershipBearingValue(shape) {
			return nil
		}
		if binding, ok := c.projectedMember(source); ok {
			return copiedStorageWithDefault(shape, binding)
		}
		initial := storageBinding{owner: c.storageOwner(source, ancestors), borrowed: c.borrowedStorage(source)}
		if initial != (storageBinding{}) {
			return &copiedStorage{shape: shape, initial: initial}
		}
	}
	return nil
}

func copiedStorageWithDefault(shape types.Type, binding storageBinding) *copiedStorage {
	if binding.copied != nil || binding == (storageBinding{}) {
		return binding.copied
	}
	return &copiedStorage{shape: shape, initial: binding}
}

func (c *checker) copiedStorageOwner(copy *copiedStorage, ancestors []ast.Node) ownership {
	if len(copy.members) == 0 {
		return c.bindingOwner(copy.initial, ancestors)
	}
	switch shape := copy.shape.(type) {
	case *types.Struct:
		for index := range shape.NumFields() {
			if ownershipBearingValue(shape.Field(index).Type()) {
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

func (c *checker) mergeCopiedStorage(prior, incoming storageBinding, ancestors []ast.Node, joined *sliceJoins) *copiedStorage {
	first, second := prior.copied, incoming.copied
	if first == second {
		return first
	}
	if first == nil {
		first = &copiedStorage{shape: second.shape, initial: storageBinding{owner: prior.owner, borrowed: prior.borrowed}}
	}
	if second == nil {
		second = &copiedStorage{shape: first.shape, initial: storageBinding{owner: incoming.owner, borrowed: incoming.borrowed}}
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

func (c *checker) copiedAccessOwner(value, addressTarget ast.Expr, ancestors []ast.Node) (ownership, bool) {
	if binding, slot, owner := c.projectedSliceMember(value, ancestors); slot != nil {
		if owner.policy != nil && !c.approved(owner.policy, ancestors) {
			return owner, true
		}
		if addressTarget != nil && !storeUsesReferenceBelow(c.pass.TypesInfo, addressTarget, slot) {
			return ownership{}, true // Replacing an outer slot or its field leaves the pointee alone.
		}
		return c.bindingOwner(binding, ancestors), true
	}
	if binding, found := c.projectedCopiedMember(value); found {
		if addressTarget != nil && !storeUsesReference(c.pass.TypesInfo, addressTarget) {
			return ownership{}, true
		}
		return c.bindingOwner(binding, ancestors), true
	}
	return ownership{}, false
}

func (c *checker) copiedLocation(value ast.Expr) (descriptorTarget, bool) {
	base, path := c.copiedMemberPath(value)
	if identifier, ok := ast.Unparen(base).(*ast.Ident); ok && len(path) != 0 {
		if variable := c.localStorageVariable(identifier, true); variable != nil {
			return descriptorTarget{variable: variable, path: path}, true
		}
	}
	return descriptorTarget{}, false
}

// Split value members from the expression that supplies their storage. The
// root can be a local value or a slice element. A pointer field selection
// follows a reference and ends this path.
func (c *checker) copiedMemberPath(value ast.Expr) (ast.Expr, []int64) {
	var path []int64
	for {
		var base ast.Expr
		switch member := c.withoutStorageWrappers(value).(type) {
		case *ast.SelectorExpr:
			selection := c.pass.TypesInfo.Selections[member]
			if selection == nil || selection.Kind() != types.FieldVal || selection.Indirect() {
				return value, path
			}
			for _, index := range slices.Backward(selection.Index()) {
				path = append(path, int64(index))
			}
			base = member.X
		case *ast.IndexExpr:
			index, fixed := c.fixedStorageIndex(member)
			if _, array := operandUnderlying(c.pass.TypesInfo.TypeOf(member.X)).(*types.Array); !array || !fixed {
				return value, path
			}
			path = append(path, index)
			base = member.X
		default:
			return value, path
		}
		if c.policy(c.pass.TypesInfo.TypeOf(base)) != nil {
			return nil, nil // Enrolled representations use their policy.
		}
		value = base
	}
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
