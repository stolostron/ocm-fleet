package protection

import "slices"

func ReturnAppendedBatch(r ShallowRecord) [][]shallowView {
	batch := make([]shallowView, 1)
	batches := append(make([][]shallowView, 0, 1), batch)
	batch[0].Items = r.view.Items
	return batches // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnAppendedRowPointer(r ShallowRecord) []*shallowView {
	rows := make([]shallowView, 1)
	out := append([]*shallowView{}, &rows[0])
	rows[0] = r.rows[0]
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func AppendThenDetach(r ShallowRecord) []shallowView {
	out := append(make([]shallowView, 0, 1), r.rows[0])
	out[0].Items = slices.Clone(out[0].Items)
	return out
}

func WriteThroughAppendedReference(r ShallowRecord) {
	out := append([][]int(nil), r.view.Items)
	out[0][0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment"
}

func AppendIntoCallerBuffer(r ShallowRecord, dst []shallowView) {
	_ = append(dst[:0:1], r.rows[0]) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: append"
}

func AppendIntoPossiblyReusedBuffer(r ShallowRecord, dst []shallowView) {
	_ = append(dst[:0], r.rows[0]) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: append"
}

func StoreThroughReusedAppend(r ShallowRecord, dst []shallowView) {
	out := append(dst[:0:1], shallowView{})
	out[0].Items = r.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: assignment"
}

func StoreThroughPossiblyReusedAppend(r ShallowRecord, dst []shallowView) {
	out := append(dst[:0], shallowView{})
	out[0].Items = r.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: assignment"
}

func StoreThroughAllocatingAppend(r ShallowRecord, dst []shallowView) {
	out := append(dst[:0:0], shallowView{})
	out[0].Items = r.view.Items
}

func ObserveAppendThroughOldAlias(r ShallowRecord) []shallowView {
	rows := []shallowView{r.rows[0]}
	_ = append(rows[:0], shallowView{Items: []int{1}})
	return rows
}

func ClearWholeAppend(r ShallowRecord, n int) []shallowView {
	rows := append(make([]shallowView, n, n+1), r.rows[0])
	clear(rows)
	return rows
}

func ClearOnlyOriginalLengthAfterAppend(r ShallowRecord, n int) []shallowView {
	rows := make([]shallowView, n, n+1)
	_ = append(rows, r.rows[0])
	clear(rows)
	return rows // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func AppendFromOldSlots(r ShallowRecord) shallowView {
	rows := []shallowView{r.rows[0], {}}
	out := append(rows[:0], rows[1], rows[0])
	return out[0]
}

func ReturnAppendedZeroValue(r ShallowRecord) []shallowView {
	var out []shallowView
	out = append(out, r.rows[0])
	return append(out) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func StoreThroughNamedReusedAppend(r ShallowRecord, dst []shallowView) {
	buffer := dst[:0:1]
	out := append(buffer, shallowView{})
	out[0].Items = r.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: assignment"
}

func StoreThroughNamedAllocatingAppend(r ShallowRecord, dst []shallowView) {
	buffer := dst[:0:0]
	out := append(buffer, shallowView{})
	out[0].Items = r.view.Items
}
