package protection

type wireView struct {
	Items []int
	Count int
}

func ReturnKeyedConvertedField(r ShallowRecord) []int {
	view := wireView(shallowView{Count: 1, Items: r.view.Items})
	return view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnDetachedConvertedField(r ShallowRecord) []int {
	view := wireView(shallowView{Count: 1, Items: append([]int(nil), r.view.Items...)})
	return view.Items
}

func ReturnShallowCopiedRows(r ShallowRecord) []shallowView {
	out := make([]shallowView, len(r.rows))
	copy(out, r.rows)
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ReturnOneShallowCopiedRow(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1)
	copy(out, r.rows[:1])
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func WriteThroughShallowCopiedRow(r ShallowRecord) {
	out := make([]shallowView, 1)
	copy(out, r.rows[:1])
	out[0].Items[0] = 7 // want "field-write"
}

func ReturnCopiedScalars(r ShallowRecord) []int {
	out := make([]int, len(r.view.Items))
	copy(out, r.view.Items)
	return out
}

func CopyThroughNamedPrefix(r ShallowRecord, dst []any) {
	copy(dst[:1], []any{0, r.view.Items})
	prefix := dst[:1]
	copy(prefix, []any{0, r.view.Items})
	copy(prefix, []any{r.view.Items}) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: copy"
}

func CopyResultUsedInCondition(r ShallowRecord) {
	rows := [][]int{r.view.Items}
	if copy(rows, [][]int{{1}}) != 1 {
		return
	}
	rows[0][0] = 7
}

func CopyResultUsedInTemporary(r ShallowRecord) {
	rows := [][]int{r.view.Items}
	n := copy(rows, [][]int{{1}})
	if n != 1 {
		return
	}
	rows[0][0] = 7
}

func StoreThroughCallerDescriptorPointer(r ShallowRecord, out *[][]int) {
	(*out)[0] = r.view.Items // want "mutable-exposure"
}

func StoreThroughNestedBorrowedSlot(r ShallowRecord, out [][]int) {
	box := [][][]int{out}
	box[0][0] = r.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: assignment"
}

func ReplacePromotedSliceField(r ShallowRecord) {
	box := struct{ shallowView }{r.view}
	box.Items = []int{1}
	box.shallowView.Items[0] = 7
}

func ReplaceExplicitEmbeddedField(r ShallowRecord) {
	box := struct{ shallowView }{r.view}
	box.shallowView.Items = []int{1}
	box.shallowView.Items[0] = 7
}

func TransferWithFixedUpperBound(r ShallowRecord, dst [][]int, i int) {
	rows := [][]int{{1}, r.view.Items}
	copy(dst[:1], rows[i:1:2])
	copy(dst[:1], rows[i:2:2]) // want "mutable-exposure"
}

func ReturnPointerToBlockLocal(r ShallowRecord) (out struct{ P *[]int }) {
	{
		s := r.view.Items
		out.P = &s
	}
	return out // want "(?s)rule: domainconstruct[.]mutable-exposure;.*operation: return"
}

func ReturnPointerToIndependentBlockLocal() (out struct{ P *[]int }) {
	{
		s := []int{1}
		out.P = &s
	}
	return out
}

func CopyInParallelAssignment(r ShallowRecord, dst [][]int) {
	rows := make([][]int, 1)
	_, _ = copy(rows, [][]int{r.view.Items}), copy(dst[:1], rows) // want "mutable-exposure"
}

func CopyInSequentialAssignments(r ShallowRecord, dst [][]int) {
	rows := make([][]int, 1)
	_ = copy(rows, [][]int{r.view.Items})
	_ = copy(dst[:1], rows) // want "mutable-exposure"
}

func CopyIntoAssertedCallerSlice(r ShallowRecord, x any) {
	if out, ok := x.([][]int); ok {
		copy(out[:1], [][]int{r.view.Items}) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: copy"
	}
}

func CopyIntoAssertedLocalSlice(r ShallowRecord) {
	var x any = make([][]int, 1)
	if out, ok := x.([][]int); ok {
		copy(out[:1], [][]int{r.view.Items})
	}
}

func CopyOverPartOfProtectedRange(r ShallowRecord) {
	out := make([]shallowView, 2)
	copy(out, r.rows[:2])
	copy(out[:1], []shallowView{{Items: []int{1}}})
	out[0].Items[0] = 7
	out[1].Items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment"
}

func ClearProtectedCopy(r ShallowRecord) []shallowView {
	out := make([]shallowView, 1)
	copy(out, r.rows[:1])
	clear(out)
	return out
}

func CopyInReverseEvaluationOrder(r ShallowRecord, dst [][]int) {
	rows := make([][]int, 1)
	_, _ = copy(dst[:1], rows), copy(rows, [][]int{r.view.Items})
}

func ShortCircuitCopy(r ShallowRecord, detach bool) [][]int {
	rows := [][]int{r.view.Items}
	if detach && copy(rows, [][]int{{1}}) != 1 {
		return nil
	}
	return rows // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ReturnCopiedAssertedLocalSlice(r ShallowRecord) [][]int {
	box := any(make([][]int, 1))
	if out, ok := box.([][]int); ok {
		copy(out[:1], [][]int{r.view.Items})
		return out // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
	}
	return nil
}

func CopyProtectedLargeRange(r ShallowRecord) {
	const length = 1 << 30
	out := make([]shallowView, length)
	copy(out, r.rows[:length])
	out[length-1].Items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment"
}
