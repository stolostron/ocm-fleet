package zeroflow

import "errors"

func RepairCopiedAppendOperand(destination []ID, valid ID) []ID {
	added := make([]ID, 1)
	result := append(destination, added...) // want "append argument contains an empty zeroflow.ID"
	added[0] = valid
	return result // want "return contains an empty zeroflow.ID"
}

func ClearCopiedAppendOperand(destination []ID, valid ID) []ID {
	added := []ID{valid}
	result := append(destination, added...)
	added[0] = ""
	return result
}

func ClearReusedAppendStorage(values []ID, valid ID) []ID {
	added := values[:1]
	added[0] = valid
	result := append(values[:0], added...)
	added[0] = "" // want "assignment stores an empty zeroflow.ID"
	return result // want "return contains an empty zeroflow.ID"
}

func ClearPointeeInCopiedAppendOperand(destination []*ID, valid ID) []*ID {
	pointer := new(valid)
	result := append(destination, []*ID{pointer}...)
	*pointer = ""
	return result // want "return contains an empty zeroflow.ID"
}

func GuardedCopyLengths(destination []ID, length int) {
	source := make([]ID, length)
	if length == 0 {
		copy(destination[:1], source)
	}
	if length == 1 {
		copy(destination[:1], source) // want "copy source contains an empty zeroflow.ID"
	}
	exactSource := make([]ID, 1)
	if length == 0 {
		copy(destination[:length], exactSource)
	}
	if length == 1 {
		copy(destination[:length], exactSource) // want "copy source contains an empty zeroflow.ID"
	}
}

func CopyIntoGuardedEmptyDestination(destination []ID) {
	if len(destination) == 0 {
		copy(destination, make([]ID, 1))
	}
	if len(destination) != 0 {
		copy(destination, make([]ID, 1)) // want "copy source may contain an empty zeroflow.ID"
	}
}

func CopyIntoGuardedNilDestination(destination []ID) {
	if destination == nil {
		copy(destination, make([]ID, 1))
	} else {
		copy(destination, make([]ID, 1)) // want "copy source may contain an empty zeroflow.ID"
	}
}

func WriteAtDynamicOffset(index int, valid ID) []ID {
	values := make([]ID, 2)
	if index != 1 {
		return []ID{valid}
	}
	values[index:index][:1][0] = valid
	return values[:1] // want "return may contain an empty zeroflow.ID"
}

func ReadAtDynamicOffset(index int, valid ID) []ID {
	values := []ID{valid, valid}
	return values[index:index][:1]
}

func ResliceThroughUnfilledCapacity(index int, valid ID) []ID {
	values := make([]ID, 1, 2)
	values[0] = valid
	return values[index:2] // want "return may contain an empty zeroflow.ID"
}

func ResliceThroughFilledPrefix(index int, valid ID) []ID {
	values := make([]ID, 1, 2)
	values[0] = valid
	return values[index:1]
}

func ResliceThroughEmptyPrefix(index int) []ID {
	values := make([]ID, 1, 2)
	return values[index:0]
}

func CopyAtGuardedOffset(index int, valid ID) []ID {
	values := []ID{valid, valid}
	if index != 1 {
		return values
	}
	copy(values[index:index][:1], make([]ID, 1))
	return values // want "return contains an empty zeroflow.ID at path .1."
}

func CopyAtDisjointGuardedOffset(index int, valid ID) []ID {
	values := []ID{valid, valid}
	if index == 1 {
		copy(values[index:index][:1], make([]ID, 1))
	}
	return values[:1]
}

func CopyEmptyAtShiftedOffset(index int, valid ID) []ID {
	values := []ID{valid, valid}
	if index == 1 {
		copy(values[index:index][:1], []ID{})
	}
	return values
}

func AppendAtUnknownPrefix(valid ID, length int) []ID {
	values := []ID{valid, valid}
	_ = append(values[:length], ID(""))
	return values // want "return may contain an empty zeroflow.ID at path \\[index\\]"
}

func AppendAtUnknownFullSlice(valid ID, length int) []ID {
	values := []ID{valid, valid}
	_ = append(values[:length:length], ID(""))
	return values
}

func AppendAtGuardedFullSlice(valid ID, length int) []ID {
	values := []ID{valid, valid}
	if length == 1 {
		_ = append(values[:length:length], ID(""))
	}
	return values
}

func AppendTooMuchAtUnknownPrefix(valid ID, length int) []ID {
	values := []ID{valid, valid}
	_ = append(values[:length], ID(""), valid, valid)
	return values
}

func AppendValidAtUnknownPrefix(valid ID, length int) []ID {
	values := []ID{valid, valid}
	_ = append(values[:length], valid)
	return values
}

func AppendPastDisjointPrefix(valid ID, length int) []ID {
	values := []ID{valid, valid, valid}
	_ = append(values[1:length], ID(""))
	return values[:1]
}

func RepairAfterUnknownPrefixAppend(valid ID, length int) []ID {
	values := []ID{valid, valid}
	_ = append(values[:length], ID(""))
	values[0], values[1] = valid, valid
	return values
}

func AppendUnknownLengthIntoSpareCapacity(valid ID, count int) []ID {
	values := []ID{valid, valid}
	_ = append(values[:1], make([]ID, count)...)
	return values // want "return may contain an empty zeroflow.ID at path .1."
}

func AppendUnknownLengthWithoutSpareCapacity(valid ID, count int) []ID {
	values := []ID{valid, valid}
	_ = append(values[:1:1], make([]ID, count)...)
	return values
}

func ReadFieldAfterAppendOfUnknownLength(valid ID, count int) ID {
	values := []projectedRow{{ID: valid}, {ID: valid}}
	_ = append(values[:1], make([]projectedRow, count)...)
	return values[1].ID // want "return may produce an empty zeroflow.ID"
}

func AppendThenRepairSource(valid ID, capacity int) []ID {
	source := make([]ID, 1, capacity)
	result := append(source, valid)
	source[0] = valid
	return result // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: return;.*path: \"\\[0\\]\""
}

func AppendThenRepairDetachedSource(valid ID) []ID {
	source := make([]ID, 1, 1)
	result := append(source, valid)
	source[0] = valid
	return result // want "return contains an empty zeroflow.ID"
}

func AppendThenRepairSharedSource(valid ID) []ID {
	source := make([]ID, 1, 2)
	result := append(source, valid)
	source[0] = valid
	return result
}

func ReadAtGuardedIndex(index int, valid ID) ID {
	values := []ID{valid, ""}
	if index == 0 {
		return values[index]
	}
	if index == 1 {
		return values[index] // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: return"
	}
	return valid
}

func ReadMixedAtUnknownIndex(index int, valid ID) ID {
	values := []ID{"", valid}
	return values[index] // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: return"
}

func ReadMixedAtFixedIndexes(valid ID, readFirst bool) ID {
	values := []ID{"", valid}
	if readFirst {
		return values[0] // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: return"
	}
	return values[1]
}

type indexedRow struct{ Sibling, Value ID }

func ReadFieldAtUnknownIndex(valid ID, index int) ID {
	rows := []indexedRow{{Value: valid}, {Value: valid}}
	return rows[index].Value
}

func ReadOnlyFieldAtUnknownIndex(valid ID, index int) ID {
	rows := []projectedRow{{ID: valid}, {ID: valid}}
	return rows[index].ID
}

func ReadFieldAtGuardedIndex(valid ID, index int) ID {
	rows := []indexedRow{{Value: valid}, {}}
	if index == 0 {
		return rows[index].Value
	}
	if index == 1 {
		return rows[index].Value // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: return;.*path: \"\""
	}
	return valid
}

func ReadFieldAtFixedIndex(valid ID) ID {
	rows := []indexedRow{{Value: valid}, {}}
	return rows[0].Value
}

func ReadMixedFieldAtUnknownIndex(valid ID, index int) ID {
	rows := []indexedRow{{Sibling: valid, Value: valid}, {Sibling: valid}}
	return rows[index].Value // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: return;.*path: \"\""
}

func clearToCapacity(values []string) { clear(values[:cap(values)]) }

func CallWithNoAccessibleCapacity(raw string, index int, use func(ID)) {
	values := [1]string{raw}
	if values[0] != "" {
		clearToCapacity(values[index:index:index])
		use(ID(values[0]))
	}
}

func CallWithAccessibleCapacity(raw string, index int, use func(ID)) {
	values := [1]string{raw}
	if values[0] != "" {
		clearToCapacity(values[index:index])
		use(ID(values[0])) // want "argument may be an empty zeroflow.ID"
	}
}

func MakeWithGuardedLength(length int, valid ID) []ID {
	if length == 0 {
		return make([]ID, length)
	}
	if length == 1 {
		return make([]ID, length) // want "return contains an empty zeroflow.ID"
	}
	return []ID{valid}
}

func zerosFor[T any](raw []byte) []T { return make([]T, len(raw)) }

func writeAfterConditionalResize(raw []byte, shrink bool) []byte {
	if shrink {
		raw = make([]byte, 1)
	}
	raw[0] = 1
	return raw
}

func writeAfterResize(raw []byte) []byte {
	raw = make([]byte, 1)
	raw[0] = 1
	return raw
}

func zerosAfterConditionalResize[T any](raw []byte, shrink bool) []T {
	return make([]T, len(writeAfterConditionalResize(raw, shrink)))
}

func zerosAfterResize[T any](raw []byte) []T {
	return make([]T, len(writeAfterResize(raw)))
}

func CopyAfterConditionalHeaderAssignment(valid ID, shrink bool) []ID {
	values := zerosAfterConditionalResize[ID]([]byte{1, 2}, shrink)
	copy(values, []ID{valid})
	return values // want "return .* an empty zeroflow.ID"
}

func CopyAfterUnconditionalHeaderAssignment(valid ID) []ID {
	values := zerosAfterResize[ID]([]byte{1, 2})
	copy(values, []ID{valid})
	return values
}

func CopyFromShiftedLength(length int, valid ID) ID {
	raw := make([]byte, length)
	if length != 1 {
		return valid
	}
	destination := []ID{valid}
	copy(destination, zerosFor[ID](raw[1:]))
	return destination[0]
}

func CopyFromFullLength(length int, valid ID) ID {
	raw := make([]byte, length)
	if length != 1 {
		return valid
	}
	destination := []ID{valid}
	copy(destination, zerosFor[ID](raw))
	return destination[0] // want `(?s)return produces an empty zeroflow.ID.*path: ""`
}

func ReadIndexedRecord() projectedRow {
	rows := make([]projectedRow, 1)
	return rows[0] // want `(?s)return contains an empty zeroflow.ID.*path: "ID"`
}

func JoinAfterDynamicClear(index int, use func(ID)) {
	if index != 1 {
		return
	}
	statuses := []error{errors.New("failure"), nil}
	clear(statuses[index:index][:1])
	if errors.Join(statuses[:1]...) != nil {
		use("") // want "argument is an empty zeroflow.ID"
	}
}

func oldHeader() []byte {
	var header []byte
	header, saved := make([]byte, 1), header
	_ = header
	return saved
}

func FillUsingOldHeader(valid ID) []ID {
	values := make([]ID, 1)
	for index := range oldHeader() {
		values[index] = valid
	}
	return values // want "return may contain an empty zeroflow.ID"
}

func ClearNil(dst []ID) {
	if dst == nil {
		clear(dst)
	}
}

func ClearGuardedEmpty(dst []ID) {
	if len(dst) == 0 {
		clear(dst)
	}
}

func ClearAfterGrowingHeader(dst []ID) {
	if len(dst) == 0 && cap(dst) > 0 {
		dst = dst[:1]
		clear(dst) // want "empty zeroflow.ID"
	}
}

func ClearNonempty(dst []ID) {
	if len(dst) > 0 {
		clear(dst) // want "empty zeroflow.ID"
	}
}

func ReuseAllocatedAppend(valid ID) []ID {
	values := append([]ID(nil), valid, valid)
	_ = append(values[:1], "")
	return values // want "return contains an empty zeroflow.ID at path .1."
}

func LimitAllocatedAppend(valid ID) []ID {
	values := append([]ID(nil), valid, valid)
	_ = append(values[:1:1], "")
	return values
}

func ReturnCleanDynamicPrefix(valid ID, end int) []ID {
	values := []ID{valid}
	return values[:end]
}

func ReturnDynamicPrefixAfterLoop(valid ID, next func() int) []ID {
	values := []ID{valid}
	for {
		end := next()
		if end == 0 {
			values[0] = ""
			continue
		}
		return values[:end] // want "return may contain an empty zeroflow.ID at path \\[0\\]"
	}
}

func ReturnCleanDynamicPrefixAfterLoop(valid ID, next func() int) []ID {
	values := []ID{valid}
	for {
		end := next()
		if end == 0 {
			continue
		}
		return values[:end]
	}
}

func ReturnDynamicSuffix(valid ID, end int) []ID {
	values := make([]ID, 2)
	values[0] = valid
	return values[1:end] // want "return may contain an empty zeroflow.ID at path \\[0\\]"
}

func ReturnCleanDynamicSuffix(valid ID, end int) []ID {
	values := make([]ID, 2)
	values[1] = valid
	return values[1:end]
}

var publishedBoundedView []ID

func PublishShiftedZeroView() {
	var values [2]ID
	publishedBoundedView = values[1:2:2] // want "assignment stores an empty zeroflow.ID at path \\[0\\]"
}

func ReadShiftedZeroView(valid ID) ID {
	values := [2]ID{valid}
	return values[1:2:2][0] // want "return produces an empty zeroflow.ID;"
}

type projectionTestRow struct{ Value, Sibling ID }

func ReadReallocatedRowField(valid ID, index int) ID {
	rows := []projectionTestRow{{Value: valid, Sibling: valid}}
	rows = append(rows, projectionTestRow{Sibling: valid})
	return rows[index].Value // want "return may produce an empty zeroflow.ID"
}

func ReadFixedReallocatedRowField(valid ID) ID {
	rows := []projectionTestRow{{Value: valid, Sibling: valid}}
	rows = append(rows, projectionTestRow{Sibling: valid})
	return rows[1].Value // want "return produces an empty zeroflow.ID"
}

func ReadValidReallocatedRowField(valid ID, index int) ID {
	rows := []projectionTestRow{{Value: valid, Sibling: valid}}
	rows = append(rows, projectionTestRow{Value: valid, Sibling: valid})
	return rows[index].Value
}

func ReadPotentiallyOverwrittenRowField(valid ID, length int) ID {
	rows := []projectionTestRow{{Value: valid, Sibling: valid}, {Value: valid, Sibling: valid}}
	_ = append(rows[:length], projectionTestRow{Sibling: valid})
	return rows[1].Value // want "return may produce an empty zeroflow.ID"
}

func ReadPreservedRowField(valid ID, length int) ID {
	rows := []projectionTestRow{{Value: valid, Sibling: valid}, {Value: valid, Sibling: valid}}
	_ = append(rows[:length:length], projectionTestRow{Sibling: valid})
	return rows[1].Value
}

func ReadFilledRowField(valid ID, index int) ID {
	rows := make([]projectionTestRow, 2)
	for j := range rows {
		rows[j].Value = valid
	}
	return rows[index].Value
}

func ReadPartiallyFilledRowField(valid ID, index int, skip bool) ID {
	rows := make([]projectionTestRow, 2)
	for j := range rows {
		if skip {
			continue
		}
		rows[j].Value = valid
	}
	return rows[index].Value // want "return may produce an empty zeroflow.ID"
}

func ReadUnfilledRowSibling(valid ID, index int) ID {
	rows := make([]projectionTestRow, 2)
	for j := range rows {
		rows[j].Value = valid
	}
	return rows[index].Sibling // want "return may produce an empty zeroflow.ID"
}

func ReturnEmptyFilledRows(valid ID) []projectionTestRow {
	rows := make([]projectionTestRow, 0)
	for j := range rows {
		rows[j].Value = valid
	}
	return rows
}

var publishedLiteralSlot *ID

func WritePublishedLiteralSlot(valid ID) {
	values := []ID{valid, valid}
	publishedLiteralSlot = &values[0]
	var empty ID
	values[0] = empty // want "assignment stores an empty zeroflow.ID"
}

func WriteNeighborOfPublishedLiteralSlot(valid ID) {
	values := []ID{valid, valid}
	publishedLiteralSlot = &values[0]
	var empty ID
	values[1] = empty
}

var publishedArrayPrefix *[1]ID
var publishedEmptyArray *[0]ID

func WritePublishedArrayPrefix(valid ID) {
	values := []ID{valid, valid}
	publishedArrayPrefix = (*[1]ID)(values)
	var empty ID
	values[0] = empty // want "assignment stores an empty zeroflow.ID"
	values[1] = empty
}

func WriteUnpublishedEmptyArray(valid ID) {
	values := []ID{valid, valid}
	publishedEmptyArray = (*[0]ID)(values)
	var empty ID
	values[0] = empty
}

func DropReferenceWithClear(valid ID, raw string, opaque func([]*string)) ID {
	if raw != "" {
		references := []*string{&raw}
		clear(references)
		opaque(references)
		return ID(raw)
	}
	return valid
}

func KeepReferenceWithDisjointClear(valid ID, raw string, opaque func([]*string)) ID {
	if raw != "" {
		references := []*string{&raw, nil}
		clear(references[1:])
		opaque(references)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func DropOnlyReferenceWithPartialClear(valid ID, raw string, opaque func([]*string)) ID {
	if raw != "" {
		references := []*string{&raw, nil}
		clear(references[:1])
		opaque(references)
		return ID(raw)
	}
	return valid
}

func ReturnCompletelyFilledRows(valid ID, length int) []projectionTestRow {
	rows := make([]projectionTestRow, length)
	for index := range rows {
		rows[index].Value = valid
		rows[index].Sibling = valid
	}
	return rows
}

func ReturnRowsWithSkippedField(valid ID, skip bool) []projectionTestRow {
	rows := make([]projectionTestRow, 2)
	for index := range rows {
		rows[index].Value = valid
		if !skip {
			rows[index].Sibling = valid
		}
	}
	return rows // want "return may contain an empty zeroflow.ID at path \\[0\\].Sibling"
}

func ReturnRowsWithPrefilledField(valid ID) []projectionTestRow {
	rows := []projectionTestRow{{Sibling: valid}, {Sibling: valid}}
	for index := range rows {
		rows[index].Value = valid
	}
	return rows
}
