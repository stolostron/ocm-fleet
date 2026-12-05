package zeroflow

import "errors"

type projectedRow struct{ ID ID }

func ReturnAfterMergedElementStore(valid ID, choose bool) []ID {
	first, second := []ID{valid}, []ID{valid}
	selected := &first[0]
	if choose {
		selected = &second[0]
	}
	*selected = ""
	return first // want "return may contain an empty zeroflow.ID at path \\[0\\]"
}

func RepairAfterMergedElementStore(valid ID, choose bool) []ID {
	first, second := []ID{valid}, []ID{valid}
	selected := &first[0]
	if choose {
		selected = &second[0]
	}
	*selected = ""
	first[0] = valid
	return first
}

func ReturnAfterDisjointMergedElementStore(valid ID, choose bool) []ID {
	first, second, third := []ID{valid}, []ID{valid}, []ID{valid}
	selected := &second[0]
	if choose {
		selected = &third[0]
	}
	*selected = ""
	return first
}

func ClearAfterPossiblyInPlaceAppend(slots []*string, raw string, valid ID) ID {
	if raw != "" {
		_ = append(slots, &raw)
		clearReferencedStrings(slots[:cap(slots)])
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func ClearAfterDisjointAppend(slots []*string, raw, other string, valid ID) ID {
	if raw != "" {
		_ = append(slots, &other)
		clearReferencedStrings(slots[:cap(slots)])
		return ID(raw)
	}
	return valid
}

func clearReferencedStrings(values []*string) {
	for _, pointer := range values {
		if pointer != nil {
			*pointer = ""
		}
	}
}

func ReturnAppendedBoxedZero() [1]any {
	var slots [1]any
	_ = append(slots[:0], ID(""))
	return slots // want "return contains an empty zeroflow.ID"
}

func ReturnClearedAppendedPointee(valid ID) [1]any {
	var slots [1]any
	_ = append(slots[:0], &valid)
	valid = ""
	return slots // want "return contains an empty zeroflow.ID"
}

func AppendWithoutChangingOriginal(valid ID) [1]any {
	var slots [1]any
	_ = append(slots[:0:0], &valid)
	valid = ""
	return slots
}

func FillLoopThenClearPointee(valid ID) []*ID {
	pointer := new(ID)
	*pointer = valid
	values := make([]*ID, 1)
	for index := range values {
		values[index] = pointer
	}
	*pointer = ""
	return values // want "return may contain an empty zeroflow.ID"
}

func FillLoopWithValidPointee(valid ID) []*ID {
	pointer := new(ID)
	*pointer = valid
	values := make([]*ID, 1)
	for index := range values {
		values[index] = pointer
	}
	return values
}

func FillLoopKeepsCopiedValue(valid ID) []ID {
	pointer := new(ID)
	*pointer = valid
	values := make([]ID, 1)
	for index := range values {
		values[index] = *pointer
	}
	*pointer = ""
	return values
}

func EmptyIndexedString() ID {
	values := []string{""}
	return ID(values[0]) // want "return produces an empty zeroflow.ID"
}

func NonemptyIndexedString() ID {
	values := []string{"valid"}
	return ID(values[0])
}

type pointerRow struct{ Pointer *ID }

func CopyIntoZeroPointerField(id ID) *ID {
	source := []pointerRow{{Pointer: &id}}
	destination := make([]pointerRow, 1)
	copy(destination, source)
	id = ""
	return destination[0].Pointer // want "return produces an empty zeroflow.ID"
}

func CopyIntoPopulatedPointerField(id ID) *ID {
	other := id
	source := []pointerRow{{Pointer: &id}}
	destination := []pointerRow{{Pointer: &other}}
	copy(destination, source)
	id = ""
	return destination[0].Pointer // want "return produces an empty zeroflow.ID"
}

func CopyRetainsOriginalPointer(id ID) *ID {
	source := []pointerRow{{Pointer: &id}}
	destination := make([]pointerRow, 1)
	copy(destination, source)
	source[0].Pointer = new(ID)
	return destination[0].Pointer
}

func SliceArrayPointer(valid ID) *[1]ID {
	values := []ID{valid, ""}
	return (*[1]ID)(values[1:]) // want "return .*empty zeroflow.ID"
}

func SliceArrayCopyBeforeRepair(valid ID) [1]ID {
	values := []ID{valid, ""}
	snapshot := [1]ID(values[1:])
	values[1] = valid
	return snapshot // want "return .*empty zeroflow.ID"
}

func SliceArrayCopyBeforeOverwrite(valid ID) [1]ID {
	values := []ID{"", valid}
	snapshot := [1]ID(values[1:])
	values[1] = ""
	return snapshot
}

func WriteThroughSliceArrayPointer(valid ID) []ID {
	values := []ID{valid, valid}
	view := (*[1]ID)(values[1:])
	view[0] = ""
	return values // want "return .*empty zeroflow.ID"
}

func ReplaceSliceArrayRegion(valid ID) []ID {
	values := []ID{valid, valid}
	*(*[1]ID)(values[1:]) = [1]ID{}
	return values // want "return .*empty zeroflow.ID"
}

func ReplaceDisjointSliceArrayRegion(valid ID) []ID {
	values := []ID{valid, valid}
	*(*[1]ID)(values[1:]) = [1]ID{}
	return values[:1]
}

func clearArrayError(statuses *[1]error) { statuses[0] = nil }

func JoinAfterSliceArrayMutation() (ID, error) {
	statuses := []error{nil, errors.New("failure")}
	clearArrayError((*[1]error)(statuses[1:]))
	return "", errors.Join(statuses...) // want "return may produce an empty zeroflow.ID"
}

func JoinAfterDisjointSliceArrayMutation() (ID, error) {
	statuses := []error{nil, errors.New("failure")}
	clearArrayError((*[1]error)(statuses[:1]))
	return "", errors.Join(statuses[1:]...)
}

func PossibleClearField(n int, valid ID, use func(ID)) {
	rows := []projectedRow{{valid}}
	clear(rows[:n])
	use(rows[0].ID) // want "argument may be an empty zeroflow.ID"
}

func ClearDoesNotReachField(n int, valid ID, use func(ID)) {
	rows := []projectedRow{{valid}, {valid}}
	if n == 0 {
		clear(rows[:n])
		use(rows[0].ID)
	}
	clear(rows[1:])
	use(rows[0].ID)
	use(rows[1].ID) // want "argument is an empty zeroflow.ID"
}

func CopyFields(valid ID, use func(ID)) {
	rows := []projectedRow{{valid}, {valid}}
	copy(rows, make([]projectedRow, 1))
	use(rows[0].ID) // want "argument is an empty zeroflow.ID"
	use(rows[1].ID)
	rows[0].ID = valid
	use(rows[0].ID)
}

func ReadOverlappingCopyAfterGuard(valid ID) ID {
	rows := [3]projectedRow{{valid}, {""}, {valid}}
	copy(rows[1:], rows[:2])
	if rows[1].ID != "" { // want "zero check on required zeroflow.ID"
		return rows[2].ID // want "return produces an empty zeroflow.ID"
	}
	return valid
}

func ReadDisjointCopyAfterGuard(raw string, valid ID) ID {
	rows := [2]projectedRow{{ID(raw)}, {""}}
	copy(rows[1:], rows[:1])
	if rows[0].ID != "" { // want "zero check on required zeroflow.ID"
		return rows[1].ID
	}
	return valid
}

func RepairFieldsWithCopy(valid ID, use func(ID)) {
	rows := make([]projectedRow, 1)
	copy(rows, []projectedRow{{valid}})
	use(rows[0].ID)
}

func ReadFieldAfterDynamicStore(valid ID, index int, use func(ID)) {
	rows := []struct{ Other, ID ID }{{valid, valid}, {valid, valid}}
	rows[index].ID = ""
	use(rows[0].ID) // want "argument may be an empty zeroflow.ID"
	use(rows[0].Other)
}

func ReturnCollectionAfterDynamicFieldStore(valid ID, index int) []projectedRow {
	rows := []projectedRow{{ID: valid}, {ID: valid}}
	rows[index].ID = ""
	return rows // want "return may contain an empty zeroflow.ID at path .*ID"
}

func ReturnCollectionAfterRepairingDynamicField(valid ID, index int) []projectedRow {
	rows := []projectedRow{{ID: valid}, {ID: valid}}
	rows[index].ID = ""
	rows[0].ID = valid
	return rows[:1]
}

func ReturnCollectionAfterDisjointFieldStore(valid ID) []projectedRow {
	rows := []projectedRow{{ID: valid}, {ID: valid}}
	rows[1].ID = ""
	return rows[:1]
}

func ReadFieldAfterDynamicElementStore(valid ID, index int, use func(ID)) {
	rows := []projectedRow{{valid}, {valid}}
	rows[index] = projectedRow{}
	use(rows[0].ID) // want "argument may be an empty zeroflow.ID"
}

func ReadFieldAfterAppend(valid ID, use func(ID)) {
	rows := []projectedRow{{valid}, {valid}}
	_ = append(rows[:1], projectedRow{})
	use(rows[0].ID)
	use(rows[1].ID) // want "argument is an empty zeroflow.ID"
}

func ReadFieldAfterAppendAllocates(valid ID, use func(ID)) {
	rows := []projectedRow{{valid}}
	_ = append(rows[:0:0], projectedRow{})
	use(rows[0].ID)
}

func CopyBranchSource(valid ID, replace bool) []ID {
	destination, source := []ID{valid}, []ID{valid}
	if replace {
		source = make([]ID, 1)
	}
	copy(destination, source)
	return destination // want "return may contain an empty zeroflow.ID"
}

func CopyValidBranchSources(first, second ID, replace bool) []ID {
	destination, source := []ID{first}, []ID{first}
	if replace {
		source = []ID{second}
	}
	copy(destination, source)
	return destination
}

func ReadFieldFromCopyOfBranchSource(valid ID, replace bool, use func(ID)) {
	destination, source := []projectedRow{{valid}}, []projectedRow{{valid}}
	if replace {
		source = make([]projectedRow, 1)
	}
	copy(destination, source)
	use(destination[0].ID) // want "argument may be an empty zeroflow.ID"
}

func CopyBranchSourceKeepsUnwrittenSlot(valid ID, skip bool) []ID {
	destination, source := make([]ID, 1), []ID{valid}
	if skip {
		source = nil
	}
	copy(destination, source)
	return destination // want "return .* an empty zeroflow.ID"
}

func CopyToBranchDestination(valid ID, chooseSecond bool) ID {
	first, second := []ID{valid}, []ID{valid}
	destination := first
	if chooseSecond {
		destination = second
	}
	copy(destination, []ID{""})
	return first[0] // want "(?s)certainty: possible.*operation: return"
}

func CopyToBranchDestinationAfterEarlyReturn(valid ID, chooseSecond, stop bool) ID {
	first, second := []ID{valid}, []ID{valid}
	destination := first
	if chooseSecond {
		destination = second
	}
	if stop {
		return valid
	}
	copy(destination, []ID{""})
	return first[0] // want "(?s)certainty: possible.*operation: return"
}

func CopyToDisjointBranchAfterEarlyReturn(valid ID, chooseSecond, stop bool) ID {
	first, second := []ID{valid}, []ID{valid}
	destination := first
	if chooseSecond {
		destination = second
	}
	if stop {
		return valid
	}
	if chooseSecond {
		copy(destination, []ID{""})
	}
	return first[0]
}

func ReturnCollectionAfterSelectedCopy(valid ID, chooseSecond bool) []ID {
	first, second := []ID{valid, valid}, []ID{valid, valid}
	destination := first
	if chooseSecond {
		destination = second
	}
	copy(destination, []ID{""})
	return first // want "(?s)certainty: possible.*operation: return.*path: \"\\[0\\]\""
}

func CopyToFixedDestination(valid ID) ID {
	first := []ID{valid}
	copy(first, []ID{""})
	return first[0] // want "(?s)certainty: known.*operation: return"
}

func CopyToDisjointDestination(valid ID) ID {
	first, second := []ID{valid}, []ID{valid}
	copy(second, []ID{""})
	return first[0]
}

func ClearBranchDestination(valid ID, chooseSecond bool) ID {
	first, second := []ID{valid}, []ID{valid}
	destination := first
	if chooseSecond {
		destination = second
	}
	clear(destination)
	return first[0] // want "(?s)certainty: possible; reason: cleared-element.*operation: return"
}

func ClearBranchDestinationAfterEarlyReturn(valid ID, chooseSecond, stop bool) ID {
	first, second := []ID{valid}, []ID{valid}
	destination := first
	if chooseSecond {
		destination = second
	}
	if stop {
		return valid
	}
	clear(destination)
	return first[0] // want "(?s)certainty: possible; reason: cleared-element.*operation: return"
}

func AppendToBranchDestination(valid ID, chooseSecond bool) ID {
	first, second := []ID{valid}, []ID{valid}
	destination := first[:0]
	if chooseSecond {
		destination = second[:0]
	}
	_ = append(destination, "")
	return first[0] // want "(?s)certainty: possible.*operation: return"
}

func CopyEmptyBranchSource(valid ID, skip bool) []ID {
	destination, source := []ID{valid}, []ID{valid}
	if skip {
		source = nil
	}
	copy(destination, source)
	return destination
}

func CopyShiftedSource(valid ID, offset int) []ID {
	destination := []ID{valid}
	source := make([]ID, 2)
	source[0] = valid
	copy(destination, source[offset:offset][:1])
	return destination // want "(?s)return may contain an empty zeroflow.ID.*certainty: possible.*path: \"\\[0\\]\""
}

func CopyGuardedSourceOffset(valid ID, offset int) []ID {
	if offset != 0 {
		return []ID{valid}
	}
	destination := make([]ID, 1)
	source := []ID{valid, ""}
	copy(destination, source[offset:offset][:1])
	return destination
}

func eraseFirstString(values []*string) { *values[0] = "" }

func ReturnAfterAppendCopiesReference(raw, other string) (ID, error) {
	source := []*string{&raw}
	values := append(source[:1:1], &other)
	source[0] = &other
	if raw == "" {
		return "", errors.New("empty identifier")
	}
	eraseFirstString(values[:1:1])
	return ID(raw), nil // want "return may produce an empty zeroflow.ID"
}

func ReturnAfterSpreadCopiesReference(raw, other string) (ID, error) {
	source := []*string{&raw}
	values := append([]*string(nil), source...)
	source[0] = &other
	if raw == "" {
		return "", errors.New("empty identifier")
	}
	eraseFirstString(values)
	return ID(raw), nil // want "return may produce an empty zeroflow.ID"
}

func ReturnAfterAppendCopiesReplacement(raw, other string) (ID, error) {
	source := []*string{&raw}
	source[0] = &other
	values := append(source[:1:1], &other)
	if raw == "" {
		return "", errors.New("empty identifier")
	}
	eraseFirstString(values[:1:1])
	return ID(raw), nil
}

func ReturnAfterChangingDisjointAppendTail(raw, other string) (ID, error) {
	source := []*string{&raw}
	values := append(source[:1:1], &other)
	if raw == "" {
		return "", errors.New("empty identifier")
	}
	eraseFirstString(values[1:2:2])
	return ID(raw), nil
}

func CallAfterCopyingPointer(raw *string, use func(ID)) {
	source := []*string{raw}
	values := make([]*string, 1)
	copy(values, source)
	other := "other"
	source[0] = &other
	if *raw != "" {
		eraseFirstString(values)
		use(ID(*raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func CallWithDisjointCopiedPointer(raw *string, use func(ID)) {
	values := make([]*string, 2)
	other := "other"
	values[0] = &other
	copy(values[1:], []*string{raw})
	if *raw != "" {
		eraseFirstString(values[:1:1])
		use(ID(*raw))
	}
}

func ReturnAfterCopyingRuntimePrefix(raw string, length int) (ID, error) {
	if raw == "" {
		return "", errors.New("empty identifier")
	}
	source := []*string{&raw}
	values := make([]*string, 1)
	if copied := copy(values, source[:length]); copied != 0 {
		eraseFirstString(values)
	}
	return ID(raw), nil // want "return may produce an empty zeroflow.ID"
}

func ReturnAfterCopyingDisjointRuntimePrefix(raw, other string, length int) (ID, error) {
	if raw == "" {
		return "", errors.New("empty identifier")
	}
	source := []*string{&other, &raw}
	values := make([]*string, 1)
	if copied := copy(values, source[:length]); copied != 0 {
		eraseFirstString(values)
	}
	return ID(raw), nil
}

func ReturnAfterCopyingVariableLengthReferences(raw string, valid ID, length int) ID {
	source, destination := make([]*string, length), make([]*string, length)
	source[0] = &raw
	copy(destination, source)
	if raw == "" {
		return valid
	}
	eraseFirstString(destination)
	return ID(raw) // want "return may produce an empty zeroflow.ID"
}

func ReturnAfterEmptyCopyOfVariableLengthReferences(raw, other string, valid ID, length int) ID {
	source, destination := make([]*string, length), make([]*string, length)
	source[0], destination[0] = &raw, &other
	copy(destination[:0], source)
	if raw == "" {
		return valid
	}
	eraseFirstString(destination)
	return ID(raw)
}

func pointerAndStatus(value *string) (*string, bool) { return value, true }

func eraseString(value *string) { *value = "" }

func ReturnAfterExactElementMutation(valid ID) []ID {
	values := []ID{valid, valid}
	eraseString((*string)(&values[1]))
	return values // want "return contains an empty zeroflow.ID at path \\[1\\]"
}

func ReturnDisjointAfterExactElementMutation(valid ID) []ID {
	values := []ID{valid, valid}
	eraseString((*string)(&values[1]))
	return values[:1]
}

func RepairAfterExactElementMutation(valid ID) []ID {
	values := []ID{valid, valid}
	eraseString((*string)(&values[1]))
	values[1] = valid
	return values
}

func CallAfterTupleAliasingPointer(raw *string, use func(ID)) {
	alias, _ := pointerAndStatus(raw)
	if *raw != "" {
		eraseString(alias)
		use(ID(*raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func CallAfterTupleDisjointPointer(raw *string, use func(ID)) {
	other := "independent"
	alias, _ := pointerAndStatus(&other)
	if *raw != "" {
		eraseString(alias)
		use(ID(*raw))
	}
}

func lengthAndStatus(value *string) (int, bool) { return len(*value), true }

func observeLength(int) {}

func CallWithTupleScalar(raw *string, use func(ID)) {
	length, _ := lengthAndStatus(raw)
	if *raw != "" {
		observeLength(length)
		use(ID(*raw))
	}
}

func orderedStores(first, second *string) {
	*first = ""
	*second = "valid"
}

func SameStorageEffect() ID {
	raw := "valid"
	orderedStores(&raw, &raw)
	return ID(raw)
}

func LastWriteWins() ID {
	raw := "valid"
	clearLast(&raw, &raw)
	return ID(raw) // want "return produces an empty zeroflow.ID"
}

func clearLast(first, second *string) {
	*first = "valid"
	*second = ""
}

func DisjointStorageEffects() ID {
	raw, other := "valid", "valid"
	orderedStores(&raw, &other)
	return ID(raw) // want "return produces an empty zeroflow.ID"
}

func BorrowedScalarStore(first, second *string, use func(ID)) {
	*first = "valid"
	*second = ""
	use(ID(*first)) // want "argument may be an empty zeroflow.ID"
}

func GuardedDisjointScalarStore(first, second *string, use func(ID)) {
	if first != second {
		*first = "valid"
		*second = ""
		use(ID(*first))
	}
	*second = ""
	*first = "valid"
	use(ID(*first))
}

func ConditionalCleanupCopy(erase bool, valid ID) []ID {
	destination, source := []ID{valid}, []ID{valid}
	defer copy(destination, source)
	if erase {
		defer clear(source)
	}
	return destination // want "return may contain an empty zeroflow.ID"
}

func ConditionalCleanupDisjoint(erase bool, valid ID) []ID {
	destination, source, other := []ID{valid}, []ID{valid}, []ID{valid}
	defer copy(destination, source)
	if erase {
		defer clear(other)
	}
	return destination
}

func ZeroOnBothPaths(erase bool) []ID {
	values := make([]ID, 1)
	if erase {
		clear(values)
	}
	return values // want "(?s)return contains an empty zeroflow.ID at path \\[0\\].*certainty: known; reason: merged-zero"
}
