package protection

func CopyBoxedReferencesToCaller(r ShallowRecord, dst []any) {
	copy(dst, []any{r.view.Items})     // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: copy"
	copy(dst[:1], []any{r.view.Items}) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: copy"
	copy(dst, []any{r.view.Count})
}

func StoreThroughNamedCallerField(r ShallowRecord, other *struct{ Rows [][]int }) {
	out := other.Rows
	out[0] = r.view.Items        // want "mutable contents"
	other.Rows[0] = r.view.Items // want "mutable contents"
	out = make([][]int, 1)
	out[0] = r.view.Items
}

func StoreAfterConditionalDetach(r ShallowRecord, out [][]int, detach bool) {
	if detach {
		out = make([][]int, 1)
	}
	out[0] = r.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: assignment"
}

func WriteThroughWholeSliceView(r ShallowRecord) {
	rows := [][]int{r.view.Items}
	rows[:][0][0] = 7 // want "modify protection.ShallowRecord"
	rows[:][0] = []int{1}
	rows[:][0][0] = 7
}

func WriteThroughJoinedSliceAfterStore(r ShallowRecord, choose bool) {
	a := [][]int{{1}}
	rows := a
	if choose {
		rows = [][]int{{2}}
	}
	a[0] = r.view.Items
	rows[0][0] = 7 // want "certainty: possible"
}

func DetachByCopy(r ShallowRecord) {
	rows := [][]int{r.view.Items}
	copy(rows, [][]int{{1}})
	rows[0][0] = 7
}

func DetachByAssignedCopy(r ShallowRecord) {
	rows := [][]int{r.view.Items}
	_ = copy(rows, [][]int{{1}})
	rows[0][0] = 7
}

func CopyProtectedReferenceIntoLocalSlice(r ShallowRecord) {
	rows := [][]int{{1}}
	copy(rows, [][]int{r.view.Items})
	rows[0][0] = 7 // want "modify protection.ShallowRecord"
}

func WriteThroughNestedShallowCopy(r ShallowRecord) {
	box := struct{ V shallowView }{r.view}
	box.V.Items[0] = 7 // want "modify protection.ShallowRecord"
	box.V = shallowView{Items: []int{1}}
	box.V.Items[0] = 7
}

func ReturnAfterPartialClear(r ShallowRecord, n int) [][]int {
	rows := [][]int{r.view.Items}
	clear(rows[:n])
	return rows // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ReturnAfterCompleteClear(r ShallowRecord) [][]int {
	rows := [][]int{r.view.Items}
	clear(rows[:1])
	return rows
}

func ReturnAfterEmptyClear(r ShallowRecord) [][]int {
	rows := [][]int{r.view.Items}
	clear(rows[:0])
	return rows // want "certainty: known"
}

func TransferThroughShortSliceViews(r ShallowRecord, other []int, dst [][]int) {
	rows := [][]int{other, r.view.Items}
	for _, item := range rows[:1:2] {
		item[0] = 7
	}
	for _, item := range rows[1:2:2] {
		item[0] = 7 // want "modify protection.ShallowRecord"
	}
	copy(dst, rows[:1:2])
	copy(dst, rows[1:2:2]) // want "mutable contents"
	copy(dst[:1], rows)
	_ = append(dst, rows[:1:2]...)
	_ = append(dst, rows[1:2:2]...) // want "mutable contents"
	_ = [1][]int(rows[:1:2])
	_ = [1][]int(rows[1:2:2]) // want "mutable-representation"
}

func ReturnSelectedFieldPointer(r ShallowRecord, choose bool) *[]int {
	a, b := r.view, r.view
	p := &a.Items
	if choose {
		p = &b.Items
	}
	return p // want "certainty: known"
}

func ReturnSelectedSliceFieldPointer(r ShallowRecord, choose bool) *[][]int {
	a, b := struct{ rows [][]int }{[][]int{r.view.Items}}, struct{ rows [][]int }{[][]int{r.view.Items}}
	p := &a.rows
	if choose {
		p = &b.rows
	}
	return p // want "certainty: known"
}

func PreserveBackingThroughParallelAssignment(r ShallowRecord) {
	rows := [][]int{{1}}
	var alias [][]int
	rows[0], alias = r.view.Items, rows
	alias[0][0] = 7 // want "modify protection.ShallowRecord"
}

func ReturnNamedDescriptorPointer(r ShallowRecord) *[][]int {
	rows := [][]int{r.view.Items}
	p := &rows
	return p // want "certainty: known"
}

func ReturnDescriptorAddress(r ShallowRecord) *[][]int {
	rows := [][]int{r.view.Items}
	return &rows // want "certainty: known"
}

func DetachedBorrowedField(r ShallowRecord, other struct{ Rows [][]int }) {
	other.Rows = make([][]int, 1)
	out := other.Rows
	out[0] = r.view.Items
}

func ConditionalFieldPointer(r ShallowRecord, choose bool) *[]int {
	a, b := r.view, shallowView{Items: []int{1}}
	p := &a.Items
	if choose {
		p = &b.Items
	}
	return p // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: return"
}

func ReturnDetachedDescriptorPointer(r ShallowRecord) *[][]int {
	rows := [][]int{r.view.Items}
	p := &rows
	rows[0] = []int{1}
	return p
}

func ReplaceSelectedFieldDescriptor(r ShallowRecord, choose bool) *[]int {
	a, b := r.view, r.view
	p := &a.Items
	if choose {
		p = &b.Items
	}
	*p = []int{1}
	return p
}

func NestedEnrolledField(r ShallowRecord) {
	box := struct {
		R ShallowRecord
		V shallowView
	}{R: r, V: r.view}
	box.R.view.Items[0] = 7 // want "modify protection.ShallowRecord"
	box.V.Items = []int{1}
	box.V.Items[0] = 7
}

func WriteThroughArraySlot(r ShallowRecord, index int) {
	rows := [2][]int{{1}, r.view.Items}
	rows[index][0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: possible;.*operation: assignment"
}

func ReturnShortSliceWithSpareCapacity(r ShallowRecord) [][]int {
	rows := [][]int{{1}, r.view.Items}
	return rows[:1:2] // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnShortSliceWithClippedCapacity(r ShallowRecord) [][]int {
	rows := [][]int{{1}, r.view.Items}
	return rows[:1:1]
}

func ReadSlotsThroughDescriptorPointer(r ShallowRecord) {
	rows := [][]int{{1}, r.view.Items}
	pointer := &rows
	(*pointer)[0][0] = 7
	(*pointer)[1][0] = 7 // want "modify protection.ShallowRecord"
	copied := *pointer
	copied[0][0] = 7
	copied[1][0] = 7 // want "modify protection.ShallowRecord"
}
