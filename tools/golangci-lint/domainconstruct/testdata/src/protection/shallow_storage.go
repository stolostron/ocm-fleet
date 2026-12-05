package protection

type shallowView struct {
	Items []int
	Count int
}

//domain:constructors NewShallowRecord
type ShallowRecord struct { // want ShallowRecord:"requires constructors"
	view shallowView
	rows []shallowView
	box  any
}

func NewShallowRecord(view shallowView, rows []shallowView, box any) ShallowRecord {
	return ShallowRecord{view, rows, box}
}

func CopiedField(record ShallowRecord) {
	view := record.view
	view.Items[0] = 7 // want "modify protection.ShallowRecord"
}

func DetachedCopiedField(record ShallowRecord) {
	view := record.view
	fresh := []int{1}
	view.Items = fresh
	view.Items[0] = 7
}

func ConditionallyDetachedField(record ShallowRecord, detach bool) {
	view := record.view
	if detach {
		fresh := []int{1}
		view.Items = fresh
	}
	view.Items[0] = 7 // want "modify protection.ShallowRecord"
}

func CopiedRangeElement(record ShallowRecord) {
	for _, view := range record.rows {
		view.Items[0] = 7 // want "modify protection.ShallowRecord"
	}
}

func DetachedRangeElement(record ShallowRecord) {
	for _, view := range record.rows {
		view.Items = []int{1}
		view.Items[0] = 7
	}
}

func StoreThroughOutputAlias(record ShallowRecord, out [][]int) {
	dst := out
	dst[0] = record.view.Items // want "do not expose mutable contents of protection.ShallowRecord"
}

func StoreThroughFreshOutput(record ShallowRecord, out [][]int) {
	dst := out
	dst = make([][]int, 1)
	dst[0] = record.view.Items
}

func WriteThroughInlineAssertion(record ShallowRecord) {
	record.box.([1][]int)[0][0] = 7 // want "modify protection.ShallowRecord"
}

func ReturnInlineAssertion(record ShallowRecord) shallowView {
	return record.box.(shallowView) // want "do not expose mutable contents of protection.ShallowRecord"
}

func ReturnIndependentAssertion(box any) shallowView {
	return box.(shallowView)
}

func ReturnScalarAssertion(record ShallowRecord) int {
	return record.box.(shallowView).Count
}

func PreserveDescriptorAcrossBlock(record ShallowRecord) {
	var pointer *[]int
	{
		items := record.view.Items
		pointer = &items
	}
	(*pointer)[0] = 7 // want "modify protection.ShallowRecord"
}

func DetachDescriptorAcrossBlock(record ShallowRecord) {
	var pointer *[]int
	{
		items := record.view.Items
		pointer = &items
	}
	*pointer = []int{1}
	(*pointer)[0] = 7
}

func ReattachCopiedDescriptor(record ShallowRecord) {
	view := record.view
	view.Items = []int{1}
	pointer := &view.Items
	*pointer = record.view.Items
	view.Items[0] = 7 // want "modify protection.ShallowRecord"
}

func KeepCopiedDescriptorDetached(record ShallowRecord) {
	view := record.view
	view.Items = []int{1}
	pointer := &view.Items
	*pointer = []int{2}
	view.Items[0] = 7
}

func PossibleParallelDescriptorWrite(record ShallowRecord, choose bool) {
	a, b := []int{1}, []int{1}
	pointer := &a
	if choose {
		pointer = &b
	}
	a, *pointer = record.view.Items, []int{1}
	a[0] = 7 // want "modify protection.ShallowRecord"
}

func DefiniteParallelDescriptorWrite(record ShallowRecord) {
	a := []int{1}
	pointer := &a
	a, *pointer = record.view.Items, []int{1}
	a[0] = 7
}

func SpreadProtectedElement(record ShallowRecord) [][]int {
	return append([][]int(nil), [][]int{record.view.Items}...) // want "do not expose mutable contents of protection.ShallowRecord"
}

func SpreadFreshElement() [][]int {
	return append([][]int(nil), [][]int{[]int{1}}...)
}

//domain:constructors NewProtectedArray
type ProtectedArray [1]int // want ProtectedArray:"requires constructors"

func NewProtectedArray(v int) ProtectedArray { return ProtectedArray{v} }

type definedArrayPointer *ProtectedArray

func WriteThroughDefinedArrayPointer(p definedArrayPointer) {
	p[0] = 7 // want "modify protection.ProtectedArray"
}

func WriteThroughPlainArrayPointer(p *[1]int) {
	p[0] = 7
}

type shallowRecordPointer = *AliasedReceiver

//domain:constructors shallowRecordPointer.Restore
type AliasedReceiver struct{ Value string } // want AliasedReceiver:"requires constructors"

func (r *AliasedReceiver) Restore(value string) { r.Value = value }

func WriteWithoutAliasedConstructor(r *AliasedReceiver) {
	r.Value = "bypass" // want "modify protection.AliasedReceiver"
}

var savedScalar int
var savedSlice []int

func saveCopiedScalar(xs []int) { savedScalar = xs[0] }
func saveSharedSlice(xs []int)  { savedSlice = xs }

func PassCopiedScalar(record ShallowRecord) {
	saveCopiedScalar(record.view.Items)
}

func PassSharedSlice(record ShallowRecord) {
	saveSharedSlice(record.view.Items) // want "do not expose mutable contents of protection.ShallowRecord"
}

type shallowLayers struct{ Rows [][]int }

func RepackProtectedInnerSlice(record ShallowRecord) {
	switch view := record.box.(type) {
	case shallowLayers:
		view.Rows = [][]int{view.Rows[0]}
		view.Rows[0][0] = 7 // want "modify protection.ShallowRecord"
	}
}

func RepackFreshInnerSlice(record ShallowRecord) {
	switch view := record.box.(type) {
	case shallowLayers:
		view.Rows = [][]int{{1}}
		view.Rows[0][0] = 7
	}
}

func ReplaceRepackedSlot(record ShallowRecord) {
	view := record.box.(shallowLayers)
	view.Rows = [][]int{view.Rows[0]}
	view.Rows[0] = []int{2}
	view.Rows[0][0] = 7
}

func ReturnCopiedDescriptor(record ShallowRecord) *[]int {
	view := record.view
	return &view.Items // want "do not expose mutable contents of protection.ShallowRecord"
}

func ReturnDetachedDescriptor(record ShallowRecord) *[]int {
	view := record.view
	view.Items = []int{1}
	return &view.Items
}

func ReplaceOneAssertedArraySlot(record ShallowRecord) {
	items := record.box.([2][]int)
	items[0] = []int{1}
	items[0][0] = 7
	items[1][0] = 7 // want "modify protection.ShallowRecord"
}

func RepackThroughLocalSlice(record ShallowRecord) {
	view := record.box.(shallowLayers)
	rows := [][]int{view.Rows[0], {1}}
	view.Rows = rows
	view.Rows[0][0] = 7 // want "modify protection.ShallowRecord"
	view.Rows[1][0] = 7
}

func RepackThroughFreshLocalSlice(record ShallowRecord) {
	view := record.box.(shallowLayers)
	rows := [][]int{{1}}
	view.Rows = rows
	view.Rows[0][0] = 7
}

func JoinRepackedSlots(record ShallowRecord, detach bool) {
	view := record.box.(shallowLayers)
	view.Rows = [][]int{view.Rows[0], {1}}
	if detach {
		view.Rows[0] = []int{2}
	}
	view.Rows[1][0] = 7
	view.Rows[0][0] = 7 // want "modify protection.ShallowRecord"
}

func StoreThroughReboundParameter(record ShallowRecord, out [][]int) {
	out = make([][]int, 1)
	dst := out
	dst[0] = record.view.Items
	out[0] = record.view.Items
}

func StoreThroughParameterView(record ShallowRecord, out [][]int) {
	dst := out[:1]
	dst[0] = record.view.Items // want "do not expose mutable contents of protection.ShallowRecord"
}

func StoreAfterConditionalParameterRebind(record ShallowRecord, out [][]int, detach bool) {
	if detach {
		out = make([][]int, 1)
	}
	dst := out[:1]
	dst[0] = record.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: assignment"
}

//domain:constructors NewShallowRegistry
type ShallowRegistry struct { // want ShallowRegistry:"requires constructors"
	entries map[int]shallowView
}

func NewShallowRegistry(entries map[int]shallowView) ShallowRegistry {
	return ShallowRegistry{entries: entries}
}

func WriteCheckedMapLookup(registry ShallowRegistry, key int) {
	if row, ok := registry.entries[key]; ok {
		row.Items[0] = 7 // want "modify protection.ShallowRegistry"
	}
}

func WriteDetachedCheckedMapLookup(registry ShallowRegistry, key int) {
	if row, ok := registry.entries[key]; ok {
		row.Items = []int{1}
		row.Items[0] = 7
	}
}

func ReplaceRepackedSlotThroughAlias(record ShallowRecord) {
	view := record.box.(shallowLayers)
	rows := [][]int{view.Rows[0], {1}}
	view.Rows = rows
	rows[0] = []int{2}
	view.Rows[0][0] = 7
	rows[1] = record.view.Items
	view.Rows[1][0] = 7 // want "modify protection.ShallowRecord"
}

func ClearRepackedBacking(record ShallowRecord) {
	view := record.box.(shallowLayers)
	rows := [][]int{view.Rows[0]}
	view.Rows = rows
	clear(rows)
	if first := view.Rows[0]; len(first) != 0 {
		first[0] = 7
	}
}

func ReplaceParallelRepackedSlots(record ShallowRecord) {
	view := record.box.(shallowLayers)
	rows := [][]int{view.Rows[0], view.Rows[0]}
	view.Rows = rows
	rows[0], rows[1] = []int{1}, []int{2}
	view.Rows[0][0] = 7
	view.Rows[1][0] = 7
}
