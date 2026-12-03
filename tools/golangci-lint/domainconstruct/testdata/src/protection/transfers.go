package protection

import "maps"

type wireRecord Record

var retainedItems []int

type itemCache struct{ items []int }

var retainedCache itemCache

func ExposePrivateSlice(record Record, channel chan<- []int, callback func([]int)) {
	retainedItems = record.items // want "(?s)domainconstruct.mutable-exposure.*operation: assignment"
	channel <- record.items     // want "(?s)domainconstruct.mutable-exposure.*operation: send"
	callback(record.items)      // want "(?s)domainconstruct.mutable-exposure.*operation: argument"
	retainItems(record.items)   // want "(?s)domainconstruct.mutable-exposure.*operation: argument"
	_ = readItems(record.items)
	callback(append([]int(nil), record.items...))
}

func ExposePrivateSliceInStore(record Record, caller *itemCache, callerMap map[string][]int, local itemCache) {
	retainedCache.items = record.items // want "(?s)domainconstruct.mutable-exposure.*operation: assignment"
	caller.items = record.items        // want "(?s)domainconstruct.mutable-exposure.*operation: assignment"
	callerMap["items"] = record.items  // want "(?s)domainconstruct.mutable-exposure.*operation: assignment"
	saveCacheItems(record.items)       // want "(?s)domainconstruct.mutable-exposure.*operation: argument"
	local.items = record.items
	retainedCache.items = append([]int(nil), local.items...)
	caller.items = append([]int(nil), record.items...)
	callerMap["copied"] = append([]int(nil), record.items...)
}

func saveCacheItems(items []int) { retainedCache.items = items }

func ExposeConvertedMap(record Record) map[int]int {
	return wireRecord(record).keys // want "(?s)domainconstruct.mutable-exposure.*operation: return"
}

func CopyConvertedScalar(record Record) int { return wireRecord(record).number }

func retainItems(items []int) { retainedItems = items }
func readItems(items []int) int { return len(items) }

func SendProtected(out chan<- Record, raw struct {
	number int
	array  [1]int
	items  []int
	keys   map[int]int
}, value Record) {
	out <- raw // want "construct protection.Record through NewRecord"
	out <- value
}

func StoreProtectedMapKey(values map[ID]int, raw [2]byte, valid ID) {
	values[raw] = 1 // want "construct protection.ID through NewID"
	values[raw]++   // want "construct protection.ID through NewID"
	values[valid] = 1
}

func CallConstrained[F ~func(ID)](callback F, valid ID) {
	callback([2]byte{1}) // want "construct protection.ID through NewID"
	callback(valid)
}

func CallConstrainedVariadic[F ~func(...ID)](callback F, valid ID, values []ID) {
	callback(valid, [2]byte{1}) // want "construct protection.ID through NewID"
	callback(values...)
}

func ConstrainedLiterals[S ~[]ID, M ~map[ID]ID](valid ID) {
	_ = S{[2]byte{1}}        // want "construct protection.ID through NewID"
	_ = M{[2]byte{1}: valid} // want "construct protection.ID through NewID"
	_ = M{valid: [2]byte{1}} // want "construct protection.ID through NewID"
	_ = S{valid}
	_ = M{valid: valid}
}

func AdvanceExactCount[T Count](value T) {
	value++ // want "construct protection.Count through NewCount"
}

func AdvanceUnderlyingInt[T ~int](value T) { value++ }

func ReturnExactArray[T ID](valid ID, raw bool) T {
	if raw {
		return [2]byte{1} // want "construct protection.ID through NewID"
	}
	return T(valid)
}

func countFromPointerField[T ~int](raw int) T {
	return (&struct{ Value T }{Value: T(raw)}).Value
}

func countFromValueField[T ~int](raw int) T {
	return (struct{ Value T }{Value: T(raw)}).Value
}

func GenericFieldConversion(raw int) {
	_ = countFromPointerField[Count](raw) // want "construct protection.Count through NewCount"
	_ = countFromValueField[Count](raw)   // want "construct protection.Count through NewCount"
}

func IntegerRangeConstruction(limit Count, plain int, values []Count) {
	for item := range limit { // want "construct protection.Count through NewCount"
		_ = item
	}
	var item Count
	for item = range limit { // want "construct protection.Count through NewCount"
		_ = item
	}
	for index := range plain {
		_ = index
	}
	for _, item = range values {
		_ = item
	}
	for range limit {
	}
	for item = range 0 {
		_ = item
	}
	for item = range -1 {
		_ = item
	}
	for item = range 2 { // want "construct protection.Count through NewCount"
		_ = item
	}
	for item = range Count(-1) { // want "construct protection.Count through NewCount"
		_ = item
	}
}

func CopyTuple() int { return copy(copyOperands()) }

func copyOperands() ([]int, []int) { return make([]int, 1), []int{7} }

func deleteOperands(values map[ID]int, raw [2]byte) (map[ID]int, [2]byte) {
	return values, raw
}

func DeleteRawKey(values map[ID]int, raw [2]byte, valid ID) {
	delete(values, raw)                         // want "construct protection.ID through NewID"
	delete(deleteOperands(values, raw))         // want "construct protection.ID through NewID"
	delete(values, valid)
}

func CopyIntoOwnedSlice(record Record, index int) {
	copy(record.items, []int{})
	copy(record.items[:0], []int{7})
	copy(record.items[index:index], []int{7})
	copy(record.items, record.items[:0])
	copy(record.array[:0], []int{7})
	copy([]int{}, record.array[:])
	type view []int
	copy(view(record.items[:0]), []int{7})
	copy(record.items, []int{7}) // want "modify protection.Record through NewRecord"
}

func CopyIntoNestedOwnedView(record Record) {
	copy(record.items[:0:0][:], []int{7})
	copy(record.items, record.items[:0:0][:])
	copy(record.items[:0][:1], []int{7}) // want "modify protection.Record through NewRecord"
}

func CopyFromOwnedSlice(record Record, linked LinkedRecord, scalars []int, pointers []*int, lists [][]int, mappings []map[int]int) {
	copy(scalars, record.items)
	copy(pointers, linked.pointers) // want "do not expose mutable contents of protection.LinkedRecord"
	copy(lists, linked.lists) // want "do not expose mutable contents of protection.LinkedRecord"
	copy(mappings, linked.mappings) // want "do not expose mutable contents of protection.LinkedRecord"
	copy(pointers[:0], linked.pointers)
	copy(pointers, linked.pointers[:0])
}

//domain:constructors newAggregateRecord
type aggregateRecord struct { // want aggregateRecord:"requires constructors"
	refs   [][1]*int
	counts []struct{ Value int }
	nested *struct{ Pointer *int }
	scalar *struct{ Count int }
}

func newAggregateRecord() aggregateRecord { return aggregateRecord{} }

func CopyAggregateElements(record aggregateRecord, refs [][1]*int, counts []struct{ Value int }) {
	copy(refs, record.refs) // want "do not expose mutable contents of protection.aggregateRecord"
	_ = append(refs, record.refs...) // want "do not expose mutable contents of protection.aggregateRecord"
	copy(counts, record.counts)
	_ = append(counts, record.counts...)
}

func ReturnDereferencedAggregate(record aggregateRecord) struct{ Pointer *int } {
	return *record.nested // want "do not expose mutable contents of protection.aggregateRecord"
}

func ReturnDereferencedScalarFields(record aggregateRecord) struct{ Count int } {
	return *record.scalar
}

func ConvertProtectedSliceToArray(record LinkedRecord, independent []*int) {
	_ = [1]*int(record.pointers) // want "do not expose mutable representation of protection.LinkedRecord"
	_ = [0]*int(record.pointers)
	_ = [1]*int(independent)
}

func ConvertProtectedScalarSliceToArray(record Record) [1]int {
	return [1]int(record.items)
}

func AppendIntoConvertedOwnedSlice(record Record) {
	type view []int
	_ = append(view(record.items[:0:0]), 7)
	_ = append(view(record.items[:0]), 7) // want "modify protection.Record through NewRecord"
}

func AppendIntoOwnedSlice(record Record, rest []int) {
	_ = append(record.items[:0], 1)       // want "modify protection.Record through NewRecord"
	_ = append(record.items[:0], rest...) // want "modify protection.Record through NewRecord"
	_ = append(record.items[:1:1], 1)
	_ = append(record.items[:1:1], rest...)
	_ = append(record.items[:0:1], 1, 2)
	_ = append(record.items[:0:1], 1) // want "modify protection.Record through NewRecord"
	_ = append(record.items[:0])
	_ = append(record.items, []int{}...)
}

func AppendSpreadIntoOwnedSlice(record Record, rest []int, length int) {
	_ = append(record.items[:0:1], make([]int, 0)...)
	_ = append(record.items[:0:1], []int{7, 8}...)
	_ = append(record.items[:0:1], []int{3: 7}...)
	_ = append(record.items[:0:1], make([]int, 2)...)
	_ = append(record.items[:0:1], []int{7}...) // want "modify protection.Record through NewRecord"
	_ = append(record.items[:0:1], rest...) // want "modify protection.Record through NewRecord"
	_ = append(record.items[:0:1], make([]int, length)...) // want "modify protection.Record through NewRecord"
}

func AppendSpreadFromOwnedSlice(record Record, linked LinkedRecord) []*int {
	_ = append([]int(nil), record.items...)
	_ = append([]*int(nil), linked.pointers[:0]...)
	return append([]*int(nil), linked.pointers...) // want "do not expose mutable contents of protection.LinkedRecord"
}

func DetachAppendFromOwnedSlice(record Record, linked LinkedRecord) []*int {
	_ = append(record.items[:1:1], 1)
	_ = append(linked.pointers[:0:1], nil, nil)
	return append(linked.pointers[:1:1], nil) // want "do not expose mutable contents of protection.LinkedRecord"
}

//domain:constructors newByteRecord
type byteRecord struct{ contents []byte } // want byteRecord:"requires constructors"

func newByteRecord() byteRecord { return byteRecord{contents: []byte{7}} }

func AppendStringIntoOwnedBytes(record byteRecord) {
	_ = append(record.contents[:0:1], "é"...)
	_ = append(record.contents[:0:1], "a"...) // want "modify protection.byteRecord through newByteRecord"
}

func AppendIntoNestedView(record Record) {
	_ = append(record.items[:0:0][:0], 7)
	_ = append(record.items[:0:1][:0], 7) // want "modify protection.Record through NewRecord"
}

func WriteAfterEmptyAppend(record Record) {
	items := append(record.items, []int{}...)
	items[0] = 7 // want "modify protection.Record through NewRecord"
	append(record.items, []int{}...)[0] = 7 // want "modify protection.Record through NewRecord"
	independent := append(record.items[:0:0], 7)
	independent[0] = 7
}

func ReturnAfterEmptyAppend(record Record) []int {
	return append(record.items, []int{}...) // want "do not expose mutable contents of protection.Record"
}

func ReturnAfterEmptyAllocatedSpread(record Record) []int {
	return append(record.items, make([]int, 0)...) // want "do not expose mutable contents of protection.Record"
}

func ReturnEmptyAppendOfZeroCapacity(record Record) []int {
	return append(record.items[:0:0], []int{}...)
}

func ClearOwnedView(record Record) {
	clear(record.items[:0])
	clear(record.items[:1]) // want "modify protection.Record through NewRecord"
	clear(record.keys) // want "modify protection.Record through NewRecord"
}

func ClearNestedOwnedView(record Record) {
	clear(record.items[:0:0][:])
	clear(record.items[:0][:1]) // want "modify protection.Record through NewRecord"
}

func ClearOwnedArrayView(record *Record) {
	clear(record.array[:0])
	clear(record.array[:1]) // want "modify protection.Record through NewRecord" "do not expose mutable contents of protection.Record"
}

func ReturnViewWithSideEffectingBound(record Record) []int {
	index := 0
	return record.items[index:advanceBound(&index):index] // want "do not expose mutable contents of protection.Record"
}

func ReturnViewWithStableBounds(record Record, index int) []int {
	return record.items[index:index:index]
}

func advanceBound(index *int) int {
	*index = 1
	return *index
}

func ConvertOwnedSlice(record Record) {
	_ = (*[1]int)(record.items) // want "do not expose mutable representation of protection.Record"
	_ = (*[0]int)(record.items)
	_ = [1]int(record.items)
}

func ConvertOwnedSliceToConstrainedArray[P ~*[1]int, E ~*[0]int, A ~[1]int, Mixed ~*[0]int | ~[1]int | ~*[1]int](record Record, independent []int) {
	_ = P(record.items) // want "do not expose mutable representation of protection.Record"
	_ = Mixed(record.items) // want "do not expose mutable representation of protection.Record"
	_ = E(record.items)
	_ = A(record.items)
	_ = P(independent)
}

func ConvertProtectedPointer[P ~*[2]byte](id *ID) P {
	return P(id) // want "do not expose mutable representation of protection.ID"
}

func BoxProtectedPointer(id *ID) any {
	return any(id)
}

func ReturnOwnedMap(record Record) map[int]int {
	return record.keys // want "do not expose mutable contents of protection.Record"
}

func ReturnClonedMap(record Record) map[int]int { return maps.Clone(record.keys) }

func ReturnMapEntry(record Record) int { return record.keys[0] }

func SliceProtectedArray[P interface{ *ID }](value P) []byte {
	return value[:] // want "do not expose mutable contents of protection.ID"
}

func UpdateProtectedArray[P interface{ *ID }](value P) {
	value[0] = 0 // want "modify protection.ID through NewID"
}

type ordinaryArray [2]byte

func SliceOrdinaryArray[P interface{ *ordinaryArray }](value P) []byte {
	value[0] = 0
	return value[:]
}

type hydrationChild struct{}

func (*hydrationChild) UnmarshalJSON([]byte) error {
	_ = HydrationParent{Number: 1} // want "construct protection.HydrationParent through NewHydrationParent"
	return nil
}

//domain:constructors NewHydrationParent
//domain:serialization json
type HydrationParent struct { // want HydrationParent:"requires constructors"
	hydrationChild
	Number int
}

func NewHydrationParent() HydrationParent { return HydrationParent{Number: 1} }

type originBuilder[T any] struct{}

func (originBuilder[T]) Build() FromPromotedConstructor {
	return FromPromotedConstructor{Number: 1}
}

type ConstructionHost struct{ originBuilder[int] }

//domain:constructors ConstructionHost.Build
type FromPromotedConstructor struct{ Number int } // want FromPromotedConstructor:"requires constructors"
