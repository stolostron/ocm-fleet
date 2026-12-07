package protection

import "slices"

func ClearOneCopiedMember(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1)
	copy(out, r.rows[:1])
	out[0].Items = nil
	return out
}

type splitRow struct{ Protected, Local []int }

func UseCopiedRowFields(r ShallowRecord) {
	rows := []splitRow{{Protected: r.view.Items, Local: []int{1}}}
	out := make([]splitRow, 1)
	copy(out, rows)
	out[0].Local[0] = 7
	row := out[0]
	row.Local[0] = 8
	row.Protected[0] = 7    // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment"
	out[0].Protected[0] = 8 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment"
}

func ReturnCopyWithSharedSibling(r ShallowRecord) []splitRow {
	out := []splitRow{{Protected: r.view.Items, Local: r.view.Items}}
	out[0].Protected = nil
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReplaceCopiedMemberThroughAlias(r ShallowRecord) []shallowView {
	out := make([]shallowView, 2)
	copy(out, r.rows[:2])
	prefix := out[:1]
	prefix[0].Items = []int{1}
	return out[:1:1]
}

func CopyAndDetachEntireRange(r ShallowRecord) []shallowView {
	out := make([]shallowView, len(r.rows))
	copy(out, r.rows)
	for i := range out {
		items := append([]int(nil), out[i].Items...)
		out[i].Items = items
	}
	return out
}

func ReturnShallowAssignedRange(r ShallowRecord) []shallowView {
	out := make([]shallowView, len(r.rows))
	for i, row := range r.rows {
		out[i] = row
	}
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func DetachEntirePrefix(r ShallowRecord) []shallowView {
	out := make([]shallowView, 2)
	copy(out, r.rows[:2])
	prefix := out[:1]
	for i := range prefix {
		prefix[i].Items = nil
	}
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func DetachWithCountedLoop(r ShallowRecord) []shallowView {
	out := make([]shallowView, len(r.rows))
	copy(out, r.rows)
	for i := 0; i < len(out); i++ {
		out[i].Items = slices.Clone(out[i].Items)
	}
	return out
}

func UseRangeRowFields(r ShallowRecord) {
	rows := []splitRow{{Protected: r.view.Items, Local: []int{1}}}
	for _, row := range rows {
		row.Local[0] = 7
		row.Protected[0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment"
	}
}

func WriteThroughSliceFieldAlias(r ShallowRecord) []struct{ Items [][]int } {
	items := make([][]int, 1)
	rows := []struct{ Items [][]int }{{items}}
	copy(items, [][]int{r.view.Items})
	return rows // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ClearThroughSliceFieldAlias(r ShallowRecord) []struct{ Items [][]int } {
	items := [][]int{r.view.Items}
	rows := []struct{ Items [][]int }{{items}}
	clear(items)
	return rows
}

func ReturnSliceContainingBlockLocalPointer(r ShallowRecord) (rows []struct{ Items *[]int }) {
	{
		items := r.view.Items
		rows = []struct{ Items *[]int }{{&items}}
	}
	return rows // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

type recursiveRows []struct {
	Rows  *recursiveRows
	Items []int
}

func ReturnSelfReferentialSlice(r ShallowRecord) recursiveRows {
	var rows recursiveRows
	rows = recursiveRows{{Rows: &rows, Items: r.view.Items}}
	return rows // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func DetachConditionally(r ShallowRecord, skip bool) []shallowView {
	out := make([]shallowView, 1)
	copy(out, r.rows[:1])
	for i := range out {
		if skip {
			continue
		}
		out[i].Items = nil
	}
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ReadNextSlotBeforeItIsReplaced(r ShallowRecord) []splitRow {
	rows := []splitRow{{}, {Protected: r.view.Items}, {}}
	out, next := rows[:2:2], rows[1:]
	for i := range out {
		out[i].Protected = nil
		out[i].Local = next[i].Protected
	}
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ReturnShallowClone(r ShallowRecord) []shallowView {
	return slices.Clone(r.rows) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ReturnNamedShallowClone(r ShallowRecord) []shallowView {
	out := slices.Clone[[]shallowView](r.rows[:1])
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnCloneWithDetachedMember(r ShallowRecord) []shallowView {
	out := slices.Clone(r.rows[:1])
	out[0].Items = slices.Clone(out[0].Items)
	return out
}

func CloneScalars(r ShallowRecord) []int {
	return slices.Clone(r.view.Items)
}

func ReturnAppendWithSpareCapacity(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1, 2)
	copy(out, r.rows[:1])
	return append(out, shallowView{}) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnNamedAllocatingAppend(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1)
	copy(out, r.rows[:1])
	out = append(out, shallowView{})
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnAppendWithUnknownLength(r ShallowRecord) []shallowView {
	out := slices.Clone(r.rows)
	return append(out, shallowView{}) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ReturnAppendWithDetachedPrefix(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1, 2)
	copy(out, r.rows[:1])
	out[0].Items = slices.Clone(out[0].Items)
	return append(out, shallowView{})
}

func DetachReusedAppendPrefix(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1, 2)
	copy(out, r.rows[:1])
	result := append(out, shallowView{})
	out[0].Items = nil
	return result
}

func ReturnAllocatingAppendPrefixAfterRebind(r ShallowRecord) []shallowView {
	out := slices.Clone(r.rows[:1])
	result := append(out[:1:1], shallowView{})
	out[0].Items = nil
	return result // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnAppendOverwritingSpareSlot(r ShallowRecord) []shallowView {
	rows := []shallowView{{Items: []int{1}}, {Items: r.view.Items}}
	return append(rows[:1], shallowView{})
}

func ReturnResliceOfCappedPrefix(r ShallowRecord, n, capacity int) []shallowView {
	rows := []shallowView{{Items: []int{1}}, {Items: r.view.Items}}
	prefix := rows[:1:1]
	return prefix[:n:capacity]
}

func ReturnPossiblyEmptyCapacity(r ShallowRecord, n, capacity int) []shallowView {
	rows := []shallowView{{Items: r.view.Items}, {Items: []int{1}}}
	prefix := rows[:1:1]
	return prefix[:n:capacity] // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func CopyIntoBoundedPrefix(r ShallowRecord, start int) []shallowView {
	dst := make([]shallowView, 1)
	src := []shallowView{{Items: []int{1}}, {Items: r.view.Items}}
	copy(dst[start:1], src)
	return dst
}

func CopySharedFirstSlotIntoBoundedPrefix(r ShallowRecord, start int) []shallowView {
	dst := make([]shallowView, 1)
	src := []shallowView{{Items: r.view.Items}, {Items: []int{1}}}
	copy(dst[start:1], src)
	return dst // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func CopyWithPossiblyEmptySource(r ShallowRecord, dst []shallowView) {
	copy(dst[:1], r.rows)     // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: copy"
	copy(dst[:1], r.rows[:1]) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: copy"
	empty := r.rows[:0]
	copy(dst[:1], empty)
}
