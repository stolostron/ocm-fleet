package domainconstruct

import (
	"fmt"
	"go/token"
	"go/types"
	"slices"
	"testing"
)

func TestJSONFieldSelectionUsesItsFullBudget(t *testing.T) {
	fields := make([]*types.Var, maxInferenceWork+1)
	for index := range fields {
		fields[index] = types.NewField(token.NoPos, nil, fmt.Sprintf("Field%d", index), types.Typ[types.Int], false)
	}
	var cache jsonFieldCache
	selected := slices.Collect(cache.fields(types.NewStruct(fields[:maxInferenceWork], nil), true))
	if len(selected) != maxInferenceWork {
		t.Errorf("selected %d out of %d fields", len(selected), maxInferenceWork)
	}
	broad := types.NewStruct(fields, nil)
	if selected := slices.Collect(cache.fields(broad, true)); len(selected) != 0 || cache[broad].complete {
		t.Errorf("incomplete field discovery published %d selected fields", len(selected))
	}
}

func TestBoxedStorageStopsAtExhaustedBudget(t *testing.T) {
	fields := make([]*types.Var, 128)
	fieldType := types.NewStruct(nil, nil)
	for index := range fields {
		fields[index] = types.NewField(token.NoPos, nil, fmt.Sprintf("Field%d", index), fieldType, false)
	}
	shape := types.NewStruct(fields, nil)
	c := &serializationChecker{}
	if selected := slices.Collect(c.jsonShape.fields(shape, true)); len(selected) != len(fields) {
		t.Fatal("fixture did not populate the field cache")
	}
	var work workBudget
	walk := boxedWalk{storage: &zeroChecker{work: &work}}
	for _, allowance := range []workBudget{1, 3} {
		allocations := testing.AllocsPerRun(3, func() {
			work = allowance
			c.checkBoxedStorage(address{}, shape, encodingOperand{use: jsonFields}, flowPoint{}, flowPoint{}, &walk)
		})
		if allocations > 8 || !work.exhausted() {
			t.Errorf("boxed storage walk with budget %d allocated %.0f times and retained %d units", allowance, allocations, work)
		}
	}
}
