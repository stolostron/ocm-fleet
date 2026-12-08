package protection

import (
	"slices"
	"time"
)

func AssignThroughFixedRowPointer(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1)
	row := &out[0]
	row.Items = r.rows[0].Items
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func DetachThroughFixedRowPointer(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1)
	copy(out, r.rows[:1])
	row := &out[0]
	(*row).Items = slices.Clone(row.Items)
	return out
}

func UsePointerAfterSliceRebind(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1)
	saved := out
	row := &out[0]
	out = make([]shallowView, 1)
	row.Items = r.rows[0].Items
	out[0].Items = []int{1}
	return saved // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnFixedRowPointer(r ShallowRecord) *shallowView {
	out := make([]shallowView, 1)
	copy(out, r.rows[:1])
	return &out[0] // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func StoreThroughSelectedRow(r ShallowRecord, second bool) []shallowView {
	out := make([]shallowView, 2)
	row := &out[0]
	if second {
		row = &out[1]
	}
	row.Items = r.view.Items
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnFirstRowAfterSelectedStore(r ShallowRecord, first bool) []int {
	out := make([]shallowView, 2)
	row := &out[1]
	if first {
		row = &out[0]
	}
	(*row).Items = r.view.Items
	return out[0].Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func DetachSelectedRow(r ShallowRecord, second bool) *shallowView {
	out := []shallowView{{Items: r.view.Items}, {Items: r.view.Items}}
	row := &out[0]
	if second {
		row = &out[1]
	}
	row.Items = slices.Clone(row.Items)
	return row
}

func DetachThroughSameSelectedRow(r ShallowRecord, second bool) []shallowView {
	out := make([]shallowView, 2)
	row := &out[0]
	if second {
		row = &out[1]
	}
	*row = r.rows[0]
	alias := row
	alias.Items = slices.Clone(alias.Items)
	return out
}

func ReturnAddressOfReachableRow(r ShallowRecord, second bool) *shallowView {
	base := []shallowView{{}, {Items: r.view.Items}}
	out := base[:1]
	if second {
		out = []shallowView{{}, {Items: []int{1}}}
	}
	if len(out) < 2 {
		return nil
	}
	return &out[1]
}

func ReturnSelectedRow(r ShallowRecord, second bool) *shallowView {
	out := []shallowView{{Items: r.view.Items}, {Items: r.view.Items}}
	row := &out[0]
	if second {
		row = &out[1]
	}
	return row // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnPossiblySharedSelectedRow(r ShallowRecord, second bool) *shallowView {
	out := []shallowView{{Items: r.view.Items}, {Items: []int{1}}}
	row := &out[0]
	if second {
		row = &out[1]
	}
	return row // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func WriteThroughNestedSliceAlias(r ShallowRecord) []shallowView {
	items := make([]shallowView, 1)
	groups := [][]shallowView{items}
	items[0].Items = r.rows[0].Items
	return groups[0] // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ClearThroughNestedSliceAlias(r ShallowRecord) []shallowView {
	items := []shallowView{r.rows[0]}
	groups := [][]shallowView{items}
	items[0].Items = nil
	return groups[0]
}

func DetachClone(r ShallowRecord) []shallowView {
	out := slices.Clone(r.rows)
	for i := range out {
		out[i].Items = slices.Clone(out[i].Items)
	}
	return out
}

func DetachClonePrefix(r ShallowRecord, n int) []shallowView {
	out := slices.Clone(r.rows)
	for i := range out[:n] {
		out[i].Items = nil
	}
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ClearWholeSlice(r ShallowRecord, n int) []shallowView {
	dst := make([]shallowView, n)
	copy(dst, r.rows[:1])
	clear(dst)
	return dst
}

func ClearOnlyPrefix(r ShallowRecord, n, k int) []shallowView {
	dst := make([]shallowView, n)
	copy(dst, r.rows[:1])
	clear(dst[:k])
	return dst // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ClearVariableSuffix(r ShallowRecord, keep int) []shallowView {
	out := slices.Clone(r.rows)
	clear(out[keep:])
	return out[:keep] // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ClearFixedSuffix(r ShallowRecord) []shallowView {
	out := slices.Clone(r.rows[:2])
	clear(out[1:])
	return out[1:2:2]
}

func ClearCloneAfterFixedRowStore(r ShallowRecord) []shallowView {
	out := slices.Clone(r.rows)
	row := &out[0]
	row.Items = r.view.Items
	clear(out)
	return out
}

func ClearLeavesSpareCapacity(r ShallowRecord, n int) []shallowView {
	dst := make([]shallowView, n, n+1)
	full := dst[:n+1]
	full[n].Items = r.rows[0].Items
	clear(dst)
	return dst // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

type pairedRow struct{ A, B []int }

func CopyFieldFromSameRow(r ShallowRecord) ([]int, []int) {
	rows := []pairedRow{{B: r.view.Items}, {B: []int{1}}}
	for i := range rows {
		rows[i].A = rows[i].B
	}
	return rows[0].A, rows[1].A // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return; value: \"rows\\[0\\][.]A\""
}

func CopyFieldFromSameRowViaTemporary(r ShallowRecord) ([]int, []int) {
	rows := []pairedRow{{B: r.view.Items}, {B: []int{1}}}
	for i, row := range rows {
		temp := row.B
		rows[i].A = temp
	}
	return rows[0].A, rows[1].A // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return; value: \"rows\\[0\\][.]A\""
}

func ReplaceScalarInRangeRow(r ShallowRecord) ([]int, []int) {
	rows := []shallowView{{Items: r.view.Items}, {Items: []int{1}}}
	for i, row := range rows {
		row.Count = 2
		rows[i] = row
	}
	return rows[0].Items, rows[1].Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return; value: \"rows\\[0\\][.]Items\""
}

func SwapFieldsWithinSameRow(r ShallowRecord) ([]int, []int) {
	rows := []pairedRow{{A: r.view.Items, B: []int{1}}, {}}
	for i := range rows {
		rows[i].A, rows[i].B = rows[i].B, rows[i].A
	}
	return rows[0].A, rows[0].B // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return; value: \"rows\\[0\\][.]B\""
}

type savedRow struct {
	Items []int
	Saved []savedRow
}

func CloneOfChangingRows(r ShallowRecord) []savedRow {
	rows := []savedRow{{}, {Items: r.view.Items}}
	for i := range rows {
		rows[i].Items = nil
		rows[i].Saved = slices.Clone(rows)
	}
	return rows[0].Saved // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func CopyWithReboundSource(r ShallowRecord) {
	src := make([]int, 0)
	for i := 0; i < 2; i++ {
		copy(r.view.Items, src) // want "field-write"
		src = []int{1}
	}
}

func CopyWithAliasToReboundSource(r ShallowRecord) {
	src := make([]int, 0)
	for i := 0; i < 2; i++ {
		alias := src
		copy(r.view.Items, alias) // want "field-write"
		src = []int{1}
	}
}

func CopyAfterResettingSourceEachIteration(r ShallowRecord) {
	src := []int{1}
	for i := 0; i < 2; i++ {
		src = make([]int, 0)
		copy(r.view.Items, src)
		src = []int{1}
	}
}

func CopyWithInvariantEmptySource(r ShallowRecord) {
	src := make([]int, 0)
	for i := 0; i < 2; i++ {
		copy(r.view.Items, src)
		src = []int{}
	}
}

//domain:constructors NewTimestampOwner
type TimestampOwner struct { // want TimestampOwner:"requires constructors"
	stamp time.Time
	ptr   *time.Time
}

func NewTimestampOwner(stamp time.Time, ptr *time.Time) TimestampOwner {
	return TimestampOwner{stamp: stamp, ptr: ptr}
}

func (r TimestampOwner) Value() time.Time {
	return r.stamp
}

func (r TimestampOwner) Values() []struct{ Stamp time.Time } {
	out := make([]struct{ Stamp time.Time }, 1)
	out[0] = struct{ Stamp time.Time }{r.stamp}
	return out
}

func (r TimestampOwner) Pointer() *time.Time {
	return r.ptr // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}
