package domainconstruct

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

// A pointer to a local slice slot captures the current backing. It does
// not follow a subsequent rebind of the slice descriptor.
type sliceSlotAddress struct {
	slice     *repackedSlice
	row       types.Type
	index     int64
	path      []int64 // Value members from the selected field back to the slot.
	selection *sliceSlotAddress
}

type sliceSlotChoice struct {
	selection *sliceSlotAddress
	target    storageSliceSpan
}

// An addressed struct literal allocates one row. Use the same address as for
// a fixed slice slot so aliases see replacements of the row's reference fields.
func (c *checker) pointerStorage(value ast.Expr, ancestors []ast.Node) storageBinding {
	if address, ok := c.withoutStorageWrappers(value).(*ast.UnaryExpr); ok && address.Op == token.AND {
		if literal, ok := ast.Unparen(address.X).(*ast.CompositeLit); ok {
			row := c.pass.TypesInfo.TypeOf(literal)
			if shape, ok := operandUnderlying(row).(*types.Struct); ok && ownershipBearingValue(row) {
				element := storageBinding{copied: c.copiedStorageSource(literal, shape, ancestors)}
				view := storageSliceView{
					storageSliceSpan: storageSliceSpan{origin: literal, end: 1, limit: 1},
					slots:            appendSliceSlots(nil, 0, 1, element),
				}
				return storageBinding{slotAddress: &sliceSlotAddress{slice: &repackedSlice{views: []storageSliceView{view}}, row: row}}
			}
		}
	}
	return c.descriptorBinding(value)
}

// Express a fixed address as a one-slot view. A branch can then join two
// addresses in the same coordinates as other views of their backing.
func (address sliceSlotAddress) fixedSlotView() *sliceSlotAddress {
	views := slices.DeleteFunc(slices.Clone(address.slice.views), func(view storageSliceView) bool {
		return view.elementReach(address.index) == isZero
	})
	if len(views) == 0 {
		return nil
	}
	address.slice = &repackedSlice{views: views, missing: address.slice.missing}
	if slices.ContainsFunc(views, func(view storageSliceView) bool { return view.dynamicLow }) {
		return &address
	}
	for index := range views {
		view := &views[index]
		start := view.low + address.index
		view.storageSliceSpan = storageSliceSpan{
			origin: view.origin, low: start, end: start + 1, limit: start + 1,
			originalEnd: view.originalEnd, // A fixed address within the original length cannot populate spare capacity.
			appendedEnd: view.appendedEnd,
		}
	}
	address.index = 0
	return &address
}

func (c *checker) sliceSlotAtExpression(value ast.Expr, ancestors []ast.Node) (sliceSlotAddress, ast.Expr, ownership) {
	base, path := c.copiedMemberPath(value)
	if slot := c.sliceIndex(base); slot != nil {
		if slice, owner := c.repackedSource(slot.X, ancestors); slice != nil {
			index, fixed := c.fixedStorageIndex(slot)
			if !fixed {
				index = unknownSliceBound
			}
			return sliceSlotAddress{slice: slice, row: c.pass.TypesInfo.TypeOf(slot), index: index, path: path}, slot, owner
		}
	}

	pointer, path := c.slotPointerPath(base, path)
	if pointer != nil {
		if target := c.descriptorBinding(pointer).slotAddress; target != nil {
			address := *target
			address.path = append(path, target.path...)
			return address, ast.Unparen(base), ownership{}
		}
	}
	return sliceSlotAddress{}, nil, ownership{}
}

func (c *checker) slotPointerPath(base ast.Expr, path []int64) (ast.Expr, []int64) {
	switch expression := ast.Unparen(base).(type) {
	case *ast.StarExpr:
		return expression.X, path
	case *ast.SelectorExpr:
		info := c.pass.TypesInfo
		selection := info.Selections[expression]
		if selection == nil || selection.Kind() != types.FieldVal || !selection.Indirect() {
			return nil, nil
		}
		pointer, ok := operandUnderlying(info.TypeOf(expression.X)).(*types.Pointer)
		if !ok {
			return nil, nil
		}
		t := pointer.Elem()
		for _, index := range selection.Index() {
			structure, ok := operandUnderlying(t).(*types.Struct)
			if !ok {
				return nil, nil // An embedded pointer follows a different backing.
			}
			t = structure.Field(index).Type()
		}
		for _, index := range slices.Backward(selection.Index()) {
			path = append(path, int64(index))
		}
		return expression.X, path
	}
	return nil, nil
}

func (c *checker) slotAddressBinding(address sliceSlotAddress, fallback storageBinding, ancestors []ast.Node) storageBinding {
	read := sliceRead{count: unknownSliceBound}
	if address.index != unknownSliceBound {
		read.offset, read.count = address.index, 1
	}
	return c.sliceMemberAcrossViews(address.slice, read, address.path, fallback, ancestors)
}

func (c *checker) mergeSlotAddress(first, second *sliceSlotAddress, ancestors []ast.Node, joined *sliceJoins) *sliceSlotAddress {
	if first == second {
		return first
	}
	if first == nil {
		first, second = second, first
	}
	var other *repackedSlice
	if second != nil {
		if first.index != second.index || !types.Identical(first.row, second.row) || !slices.Equal(first.path, second.path) {
			return nil
		}
		other = second.slice
	}
	address := *first
	address.slice = c.mergeRepackedSlices(first.slice, other, ancestors, joined)
	address.selection = &address
	return &address
}
