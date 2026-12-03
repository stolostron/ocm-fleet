package decodeflow

import (
	"database/sql"
	"encoding/json"
	"errors"
	"iter"

	"encodingvalues"
)

func DecodeThroughNamedInterface(data []byte) (encodingvalues.ID, error) {
	type box any
	var id encodingvalues.ID
	out := box(&id)
	if err := json.Unmarshal(data, out); err != nil {
		return "", err
	}
	return id, nil
}

//domain:constructors NewConditionalDecodeID
type ConditionalDecodeID string

func NewConditionalDecodeID(separate bool) (ConditionalDecodeID, error) {
	id := ConditionalDecodeID("valid")
	var other string
	out := any((*string)(&id))
	if separate {
		out = &other
	}
	if err := json.Unmarshal([]byte(`""`), &out); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty decodeflow.ConditionalDecodeID"
}

func DecodeWithUnresolvedSlotBranch(valid encodingvalues.ID, other any, separate bool) (encodingvalues.ID, error) {
	out := any((*string)(&valid))
	if separate {
		out = other
	}
	if err := json.Unmarshal([]byte(`""`), &out); err != nil {
		return "", err
	}
	return valid, nil // want "return may produce an empty encodingvalues.ID"
}

func DecodeWithDisjointSlotBranches(valid encodingvalues.ID, choose bool) (encodingvalues.ID, error) {
	var first, second string
	out := any(&first)
	if choose {
		out = &second
	}
	if err := json.Unmarshal([]byte(`""`), &out); err != nil {
		return "", err
	}
	return valid, nil
}

func DecodeWithConditionalSlotCannotInitialize(data []byte, choose bool, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	out := any(&id)
	if choose {
		out = &valid
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	return id, nil // want "return .* an empty encodingvalues.ID"
}

func DecodeWithValidatedSlotBranches(data []byte, choose bool, id, other encodingvalues.ID) (encodingvalues.ID, error) {
	out := any(&id)
	if choose {
		out = &other
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	return id, nil
}

func AppendingAtCapacityKeepsDecoderDestination(data []byte, more []*encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := []*encodingvalues.ID{&id}
	_ = append(slots[:1:1], more...)
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return id, nil
}

func AppendingAtDynamicLowCanReplaceDecoderDestination(data []byte, index int, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [2]*encodingvalues.ID{nil, &id}
	_ = append(slots[index:1], &valid)
	if err := json.Unmarshal(data, slots[1]); err != nil {
		return "", err
	}
	return id, nil // want "return produces an empty encodingvalues.ID"
}

func AppendingAtDynamicLowKeepsDisjointDestination(data []byte, index int, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [2]*encodingvalues.ID{&id, nil}
	_ = append(slots[index:1], &valid)
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return id, nil
}

func AppendingAtDynamicLowMustAllocate(data []byte, index int, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [2]*encodingvalues.ID{nil, &id}
	_ = append(slots[index:2:2], &valid)
	if err := json.Unmarshal(data, slots[1]); err != nil {
		return "", err
	}
	return id, nil
}

func AppendingTooManyPointersMustAllocate(data []byte, index int, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [2]*encodingvalues.ID{nil, &id}
	_ = append(slots[index:1], &valid, &valid)
	if err := json.Unmarshal(data, slots[1]); err != nil {
		return "", err
	}
	return id, nil
}

func AppendingOnePointerKeepsLaterDestination(data []byte, index int, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [3]*encodingvalues.ID{nil, nil, &id}
	_ = append(slots[index:1], &valid)
	if err := json.Unmarshal(data, slots[2]); err != nil {
		return "", err
	}
	return id, nil
}

func SuccessfulRawDecodeCanInvalidateElement(valid encodingvalues.ID) []encodingvalues.ID {
	values := []encodingvalues.ID{valid, valid}
	if err := json.Unmarshal([]byte(`""`), (*string)(&values[0])); err != nil {
		return nil
	}
	return values // want "return may contain an empty encodingvalues.ID"
}

func SuccessfulRawDecodeCanInvalidateDynamicElement(valid encodingvalues.ID, index int) []encodingvalues.ID {
	values := []encodingvalues.ID{valid, valid}
	if err := json.Unmarshal([]byte(`""`), (*string)(&values[index])); err != nil {
		return nil
	}
	return values[:1] // want "return may contain an empty encodingvalues.ID"
}

func DecodeThroughDefinedPointerDoesNotInitialize() (encodingvalues.ID, error) {
	var id encodingvalues.ID
	if err := json.Unmarshal([]byte(`""`), encodingvalues.IDPointer(&id)); err != nil { // want "conversion uses an empty encodingvalues.ID"
		return "", err
	}
	return id, nil // want "return .* an empty encodingvalues.ID"
}

func DecodeThroughDefinedPointerOverwrites(valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	if err := json.Unmarshal([]byte(`""`), encodingvalues.IDPointer(&id)); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func DecodeThroughDefinedPointerOverwritesElement(valid encodingvalues.ID) []encodingvalues.ID {
	values := []encodingvalues.ID{valid}
	if err := json.Unmarshal([]byte(`""`), encodingvalues.IDPointer(&values[0])); err != nil {
		return nil
	}
	return values // want "return may contain an empty encodingvalues.ID"
}

func DecodeThroughPointerAliasInitializes(data []byte) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	if err := json.Unmarshal(data, encodingvalues.IDPointerAlias(&id)); err != nil {
		return "", err
	}
	return id, nil
}

func ScanThroughDefinedPointerDoesNotInitialize(row *sql.Row) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	if err := row.Scan(encodingvalues.IDPointer(&id)); err != nil { // want "conversion uses an empty encodingvalues.ID"
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func ScanThroughDefinedPointerCanOverwrite(rows *sql.Rows, valid encodingvalues.ID) encodingvalues.ID {
	id := valid
	if err := rows.Scan(encodingvalues.IDPointer(&id)); err != nil {
		return valid
	}
	return id // want "return may produce an empty encodingvalues.ID"
}

func ScanThroughPointerAliasInitializes(row *sql.Row) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	if err := row.Scan(encodingvalues.IDPointerAlias(&id)); err != nil {
		return "", err
	}
	return id, nil
}

func ScanRawThroughRuntimePrefix(rows *sql.Rows, length int, valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	destinations := []any{(*string)(&id)}
	if err := rows.Scan(destinations[:length]...); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func ScanNativeThroughRuntimePrefix(rows *sql.Rows, length int) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	destinations := []any{&id}
	if err := rows.Scan(destinations[:length]...); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func ScanRawThroughEmptyPrefix(rows *sql.Rows, valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	destinations := []any{(*string)(&id)}
	if err := rows.Scan(destinations[:0]...); err != nil {
		return "", err
	}
	return id, nil
}

func ScanNativeThroughKnownSlice(rows *sql.Rows) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	destinations := []any{&id}
	if err := rows.Scan(destinations...); err != nil {
		return "", err
	}
	return id, nil
}

func ScanThroughSelectedRawSlot(rows *sql.Rows, selected bool, valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	var other string
	destinations := []any{&other}
	if selected {
		destinations[0] = (*string)(&id)
	}
	if err := rows.Scan(destinations...); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func ScanThroughDisjointSelectedSlot(rows *sql.Rows, selected bool, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var first, second string
	destinations := []any{&first}
	if selected {
		destinations[0] = &second
	}
	if err := rows.Scan(destinations...); err != nil {
		return "", err
	}
	return valid, nil
}

func RawDecodeCanInvalidateBorrowedAlias(first, second *encodingvalues.ID, valid encodingvalues.ID) encodingvalues.ID {
	if err := json.Unmarshal([]byte(`""`), (*string)(second)); err != nil {
		return valid
	}
	return *first // want "return may produce an empty encodingvalues.ID"
}

func RawDecodeKeepsDistinctBorrowedValue(first, second *encodingvalues.ID, valid encodingvalues.ID) encodingvalues.ID {
	if first == second {
		return valid
	}
	if err := json.Unmarshal([]byte(`""`), (*string)(second)); err != nil {
		return valid
	}
	return *first
}

func DecodeShortArrayElement(valid encodingvalues.ID) [][1]encodingvalues.ID {
	values := [2][1]encodingvalues.ID{{valid}, {valid}}
	if err := json.Unmarshal([]byte(`[]`), &values[1]); err != nil {
		return nil
	}
	return values[:] // want "return may contain an empty encodingvalues.ID at path \\[1\\]\\[0\\]"
}

func DecodeShortDisjointArrayElement(valid encodingvalues.ID) [][1]encodingvalues.ID {
	values := [2][1]encodingvalues.ID{{valid}, {valid}}
	if err := json.Unmarshal([]byte(`[]`), &values[1]); err != nil {
		return nil
	}
	return values[:1]
}

func DecodeArrayElementWithNativeHook(valid encodingvalues.ArrayID) []encodingvalues.ArrayID {
	values := [1]encodingvalues.ArrayID{valid}
	if err := json.Unmarshal([]byte(`[]`), &values[0]); err != nil {
		return nil
	}
	return values[:]
}

func DynamicNativeDecodeCannotProveInitialization(data []byte, index int) {
	values := make([]encodingvalues.ID, 2)
	if err := json.Unmarshal(data, &values[index]); err != nil {
		return
	}
	consume(values[0]) // want "argument may be an empty encodingvalues.ID"
}

type decodeRow struct {
	Other encodingvalues.ID
	ID    encodingvalues.ID
	Label string
}

func SuccessfulRawDecodeCanInvalidateElementField(valid encodingvalues.ID) []decodeRow {
	rows := []decodeRow{{Other: valid, ID: valid}, {Other: valid, ID: valid}}
	if err := json.Unmarshal([]byte(`""`), (*string)(&rows[1].ID)); err != nil {
		return nil
	}
	consume(rows[1].Other)
	return rows // want "return may contain an empty encodingvalues.ID at path \\[1\\][.]ID"
}

func SuccessfulDecodeKeepsUnrelatedElementField(valid encodingvalues.ID, data []byte) []decodeRow {
	rows := []decodeRow{{Other: valid, ID: valid}}
	if err := json.Unmarshal(data, &rows[0].Label); err != nil {
		return nil
	}
	if err := json.Unmarshal(data, &rows[0].ID); err != nil {
		return nil
	}
	return rows
}

func SuccessfulRawDecodeCanInvalidateNestedArray(valid encodingvalues.ID) [1][1]encodingvalues.ID {
	rows := [1][1]encodingvalues.ID{{valid}}
	if err := json.Unmarshal([]byte(`""`), (*string)(&rows[0][0])); err != nil {
		return [1][1]encodingvalues.ID{{valid}}
	}
	return rows // want "return may contain an empty encodingvalues.ID at path \\[0\\]\\[0\\]"
}

func SuccessfulRawDecodeKeepsDisjointNestedArray(valid encodingvalues.ID) [1][1]encodingvalues.ID {
	rows := [2][1]encodingvalues.ID{{valid}, {valid}}
	if err := json.Unmarshal([]byte(`""`), (*string)(&rows[1][0])); err != nil {
		return [1][1]encodingvalues.ID{{valid}}
	}
	return [1][1]encodingvalues.ID(rows[:1])
}

func ReadFieldAfterDynamicDecode(valid encodingvalues.ID, index int) {
	rows := []decodeRow{{Other: valid, ID: valid}, {Other: valid, ID: valid}}
	if err := json.Unmarshal([]byte(`""`), (*string)(&rows[index].ID)); err != nil { // want "conversion may use an empty encodingvalues.ID"
		return
	}
	consume(rows[0].ID) // want "argument may be an empty encodingvalues.ID"
	consume(rows[0].Other)
}

func EncodingKeepsIgnoringOmittedElementField(valid encodingvalues.ID) {
	rows := []struct {
		Hidden encodingvalues.ID `json:"-"`
		Other  encodingvalues.ID
	}{{Hidden: valid, Other: valid}}
	if err := json.Unmarshal([]byte(`""`), (*string)(&rows[0].Hidden)); err != nil {
		return
	}
	json.Marshal(rows)
}

func SuccessfulDecodeThroughPointerSlot(valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	raw := (*string)(&id)
	if err := json.Unmarshal([]byte(`""`), &raw); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func SuccessfulDecodeThroughDisjointPointerSlot(valid encodingvalues.ID) (encodingvalues.ID, error) {
	id, other := valid, valid
	raw := (*string)(&other)
	if err := json.Unmarshal([]byte(`""`), &raw); err != nil {
		return "", err
	}
	return id, nil
}

func NativePointerSlotDecodeCanLeavePointeeZero(data []byte) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	pointer := &id
	if err := json.Unmarshal(data, &pointer); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

type decoderSlot struct{ ID *encodingvalues.ID }

func DecodeCannotProveDynamicOrigin(data []byte, write, read int) (encodingvalues.ID, error) {
	var id, other encodingvalues.ID
	parents := [2]decoderSlot{{ID: &other}, {ID: &other}}
	parents[write] = decoderSlot{ID: &id}
	slots := [1]decoderSlot{parents[read]}
	if err := json.Unmarshal(data, slots[0].ID); err != nil {
		return "", err
	}
	return id, nil // want "return produces an empty encodingvalues.ID"
}

func DecodeProvesFixedOrigin(data []byte) (encodingvalues.ID, error) {
	var id, other encodingvalues.ID
	parents := [2]decoderSlot{{ID: &other}, {ID: &other}}
	parents[0] = decoderSlot{ID: &id}
	slots := [1]decoderSlot{parents[0]}
	if err := json.Unmarshal(data, slots[0].ID); err != nil {
		return "", err
	}
	return id, nil
}

func DecodeAfterCaptureChangesSlot(data []byte) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var slot *encodingvalues.ID
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		<-start
		if other, err := encodingvalues.NewID("replacement"); err == nil {
			slot = &other
		}
		close(done)
	}()
	slot = &id
	close(start)
	<-done
	if err := json.Unmarshal(data, slot); err != nil {
		return "", err
	}
	return id, nil // want "return produces an empty encodingvalues.ID"
}

func keepLocalSlot(**encodingvalues.ID) {}

func replaceBoxedSlot(slot any, value *encodingvalues.ID) { *slot.(**encodingvalues.ID) = value }

func DecodeAfterBoxedSlotChanges(data []byte, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [1]*encodingvalues.ID{&id}
	replaceBoxedSlot(&slots[0], &valid) // want "argument is an empty encodingvalues.ID"
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func DecodeAfterReadOnlySibling(data []byte, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [2]*encodingvalues.ID{&id, &valid}
	keepLocalSlot(&slots[1])
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return id, nil
}

func DecodeAfterBoxedSiblingChanges(data []byte, first, second encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [2]*encodingvalues.ID{&id, &first}
	replaceBoxedSlot(&slots[1], &second)
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return id, nil
}

var globalDecoderSlot *encodingvalues.ID

func replaceGlobalDecoderSlot(_ **encodingvalues.ID, next *encodingvalues.ID) {
	globalDecoderSlot = next
}

func DecodeAfterGlobalSlotChanges(data []byte, valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	globalDecoderSlot = &id
	replaceGlobalDecoderSlot(&globalDecoderSlot, &valid)
	id = "" // want "assignment stores an empty encodingvalues.ID"
	if err := json.Unmarshal(data, globalDecoderSlot); err != nil {
		return "", err
	}
	return id, nil // want "return .* an empty encodingvalues.ID"
}

func DecodeAfterPrivateSlotHandoff(data []byte) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var slot *encodingvalues.ID
	keepLocalSlot(&slot)
	slot = &id
	done := make(chan struct{})
	go close(done)
	<-done
	if err := json.Unmarshal(data, slot); err != nil {
		return "", err
	}
	return id, nil
}

//domain:constructors NewScalarDecodedRecord NewScalarDecodedRecordWithWitness NewRepairedScalarDecodedRecord NewScalarDecodedRecordAfterIterator
type scalarDecodedRecord struct {
	Name    string
	Version int
}

func NewScalarDecodedRecord() (scalarDecodedRecord, error) {
	var value scalarDecodedRecord
	value.Name = "ready"
	if err := json.Unmarshal([]byte(`""`), &value.Name); err != nil {
		return scalarDecodedRecord{}, err
	}
	return value, nil // want "return may produce a zero decodeflow.scalarDecodedRecord"
}

func NewScalarDecodedRecordWithWitness() (scalarDecodedRecord, error) {
	var value scalarDecodedRecord
	value.Name = "ready"
	value.Version = 1
	if err := json.Unmarshal([]byte(`""`), &value.Name); err != nil {
		return scalarDecodedRecord{}, err
	}
	return value, nil
}

func NewRepairedScalarDecodedRecord() (scalarDecodedRecord, error) {
	var value scalarDecodedRecord
	value.Name = "ready"
	if err := json.Unmarshal([]byte(`""`), &value.Name); err != nil {
		return scalarDecodedRecord{}, err
	}
	value.Name = "restored"
	return value, nil
}

func NewScalarDecodedRecordAfterIterator(records iter.Seq[scalarDecodedRecord]) (scalarDecodedRecord, error) {
	var value scalarDecodedRecord
	found := false
	for record := range records {
		value = record
		found = true
	}
	if !found {
		return scalarDecodedRecord{}, errors.New("missing record")
	}
	value.Name = ""
	return value, nil // want "return may produce a zero decodeflow.scalarDecodedRecord"
}

func SuccessfulDecodeKeepsDisjointElement(valid encodingvalues.ID) []encodingvalues.ID {
	values := []encodingvalues.ID{valid, valid}
	if err := json.Unmarshal([]byte(`""`), (*string)(&values[0])); err != nil {
		return nil
	}
	return values[1:]
}

func SuccessfulNativeDecodeRestoresElement(data []byte, valid encodingvalues.ID) []encodingvalues.ID {
	values := []encodingvalues.ID{valid}
	if err := json.Unmarshal(data, &values[0]); err != nil {
		return nil
	}
	return values
}

func ShortJSONDecodeClearsArray(valid encodingvalues.ID) ([1]encodingvalues.ID, error) {
	values := [1]encodingvalues.ID{valid}
	if err := json.Unmarshal([]byte(`[]`), &values); err != nil {
		return [1]encodingvalues.ID{}, err
	}
	return values, nil // want "return may contain an empty encodingvalues.ID"
}

func DecodeThroughAliasedSliceHeader(valid encodingvalues.ID) (encodingvalues.ID, error) {
	values := [][1]encodingvalues.ID{{valid}}
	alias := values
	if err := json.Unmarshal([]byte("[[]]"), &values); err != nil {
		return "", err
	}
	return alias[0][0], nil // want "return may produce an empty encodingvalues.ID"
}

var publishedJSONSlice *[][1]encodingvalues.ID

func replacePublishedJSONSlice(next [][1]encodingvalues.ID) { *publishedJSONSlice = next }

func ReadAliasAfterPublishedSliceIsReplaced(valid encodingvalues.ID) (encodingvalues.ID, error) {
	original := [][1]encodingvalues.ID{{valid}}
	destination := original
	publishedJSONSlice = &destination
	replacePublishedJSONSlice([][1]encodingvalues.ID{{valid}})
	if err := json.Unmarshal([]byte(`[[]]`), &destination); err != nil {
		return "", err
	}
	return original[0][0], nil
}

func ReturnAfterDecodeThroughAliasedSliceHeader(valid encodingvalues.ID) ([][1]encodingvalues.ID, error) {
	values := [][1]encodingvalues.ID{{valid}}
	alias := values
	if err := json.Unmarshal([]byte("[[]]"), &values); err != nil {
		return nil, err
	}
	return alias, nil // want "return may contain an empty encodingvalues.ID"
}

type rowWithArray struct{ IDs [1]encodingvalues.ID }

func ReadArrayFieldAfterDefaultDecode(valid encodingvalues.ID) (encodingvalues.ID, error) {
	row := rowWithArray{IDs: [1]encodingvalues.ID{valid}}
	if err := json.Unmarshal([]byte(`{"IDs":[]}`), &row); err != nil {
		return "", err
	}
	return row.IDs[0], nil // want "return may produce an empty encodingvalues.ID"
}

func ReadIgnoredArrayFieldAfterDefaultDecode(valid encodingvalues.ID) (encodingvalues.ID, error) {
	row := rowWithIgnoredArray{IDs: [1]encodingvalues.ID{valid}}
	if err := json.Unmarshal([]byte(`{"IDs":[]}`), &row); err != nil {
		return "", err
	}
	return row.IDs[0], nil
}

func ReadArrayFieldAfterNativeDecode(valid encodingvalues.ID) (encodingvalues.ID, error) {
	row := rowWithDecodeHook{IDs: [1]encodingvalues.ID{valid}}
	if err := json.Unmarshal([]byte(`{"IDs":[]}`), &row); err != nil {
		return "", err
	}
	return row.IDs[0], nil
}

func DecodeThroughReusedNestedArray(valid encodingvalues.ID) ([]rowWithArray, error) {
	rows := []rowWithArray{{IDs: [1]encodingvalues.ID{valid}}}
	destination := rows
	if err := json.Unmarshal([]byte(`[{"IDs":[]}]`), &destination); err != nil {
		return nil, err
	}
	return rows, nil // want "return may contain an empty encodingvalues.ID at path \\[0\\].IDs\\[0\\]"
}

func DecodeThroughDetachedNestedArray(valid encodingvalues.ID) ([]rowWithArray, error) {
	rows := []rowWithArray{{IDs: [1]encodingvalues.ID{valid}}}
	destination := rows[:0:0]
	if err := json.Unmarshal([]byte(`[{"IDs":[]}]`), &destination); err != nil {
		return nil, err
	}
	return rows, nil
}

type rowWithIgnoredArray struct {
	IDs [1]encodingvalues.ID `json:"-"`
}

func DecodeThroughIgnoredNestedArray(valid encodingvalues.ID) ([]rowWithIgnoredArray, error) {
	rows := []rowWithIgnoredArray{{IDs: [1]encodingvalues.ID{valid}}}
	destination := rows
	if err := json.Unmarshal([]byte(`[{"IDs":[]}]`), &destination); err != nil {
		return nil, err
	}
	return rows, nil
}

type rowWithDecodeHook struct{ IDs [1]encodingvalues.ID }

func (*rowWithDecodeHook) UnmarshalJSON([]byte) error { return nil }

func DecodeThroughNestedArrayWithHook(valid encodingvalues.ID) ([]rowWithDecodeHook, error) {
	rows := []rowWithDecodeHook{{IDs: [1]encodingvalues.ID{valid}}}
	destination := rows
	if err := json.Unmarshal([]byte(`[{"IDs":[]}]`), &destination); err != nil {
		return nil, err
	}
	return rows, nil
}

type ArrayRowHook struct{}

func (*ArrayRowHook) UnmarshalJSON([]byte) error { return nil }

func DecodeUnnamedArrayRowWithPromotedHook(valid encodingvalues.ID) ([]struct {
	ArrayRowHook
	IDs [1]encodingvalues.ID
}, error) {
	rows := []struct {
		ArrayRowHook
		IDs [1]encodingvalues.ID
	}{{IDs: [1]encodingvalues.ID{valid}}}
	destination := rows
	if err := json.Unmarshal([]byte(`[{"IDs":[]}]`), &destination); err != nil {
		return nil, err
	}
	return rows, nil // want "return may contain an empty encodingvalues.ID at path \\[0\\].IDs\\[0\\]"
}

type rowWithPromotedHook struct {
	ArrayRowHook
	IDs [1]encodingvalues.ID
}

func DecodeNamedArrayRowWithPromotedHook(valid encodingvalues.ID) ([]rowWithPromotedHook, error) {
	rows := []rowWithPromotedHook{{IDs: [1]encodingvalues.ID{valid}}}
	destination := rows
	if err := json.Unmarshal([]byte(`[{"IDs":[]}]`), &destination); err != nil {
		return nil, err
	}
	return rows, nil
}

func DecodeIntoDynamicSliceStart(index int, valid encodingvalues.ID) ([][1]encodingvalues.ID, error) {
	rows := [][1]encodingvalues.ID{{valid}, {valid}}
	destination := rows[index:index]
	if err := json.Unmarshal([]byte(`[[]]`), &destination); err != nil {
		return nil, err
	}
	return rows, nil // want "return may contain an empty encodingvalues.ID at path \\[0\\]\\[0\\]"
}

func DecodeIntoDynamicSliceWithoutCapacity(index int, valid encodingvalues.ID) ([][1]encodingvalues.ID, error) {
	rows := [][1]encodingvalues.ID{{valid}, {valid}}
	destination := rows[index:index:index]
	if err := json.Unmarshal([]byte(`[[]]`), &destination); err != nil {
		return nil, err
	}
	return rows, nil
}

func DecodeIntoSliceSpareCapacity(valid encodingvalues.ID) (encodingvalues.ID, error) {
	backing := [1][1]encodingvalues.ID{{valid}}
	output := backing[:0]
	if err := json.Unmarshal([]byte("[[]]"), &output); err != nil {
		return "", err
	}
	return backing[0][0], nil // want "return .* an empty encodingvalues.ID"
}

func DecodeIntoDisjointSliceCapacity(valid encodingvalues.ID) (encodingvalues.ID, error) {
	backing := [2][1]encodingvalues.ID{{valid}, {valid}}
	output := backing[:0:1]
	if err := json.Unmarshal([]byte("[[]]"), &output); err != nil {
		return "", err
	}
	return backing[1][0], nil
}

func DecodeIntoIndependentSlice(valid encodingvalues.ID) (encodingvalues.ID, error) {
	values := [][1]encodingvalues.ID{{valid}}
	other := [][1]encodingvalues.ID{{valid}}
	if err := json.Unmarshal([]byte("[[]]"), &other); err != nil {
		return "", err
	}
	return values[0][0], nil
}

func ShortJSONDecodeClearsElement(valid encodingvalues.ID, decoder *json.Decoder) (encodingvalues.ID, error) {
	values := [1]encodingvalues.ID{valid}
	if err := decoder.Decode(&values); err != nil {
		return "", err
	}
	return values[0], nil // want "return may .* an empty encodingvalues.ID"
}

type rowWithIDArray struct {
	ID    encodingvalues.ID
	Other [1]encodingvalues.ID
}

func ReadSiblingOfArrayAfterDecode(valid encodingvalues.ID) (encodingvalues.ID, error) {
	rows := []rowWithIDArray{{ID: valid, Other: [1]encodingvalues.ID{valid}}}
	field := &rows[0].ID
	destination := rows
	if err := json.Unmarshal([]byte(`[{"Other":[]}]`), &destination); err != nil {
		return "", err
	}
	return *field, nil
}

func ReadClearedArrayFieldAfterDecode(valid encodingvalues.ID) (encodingvalues.ID, error) {
	rows := []rowWithIDArray{{ID: valid, Other: [1]encodingvalues.ID{valid}}}
	field := &rows[0].Other[0]
	destination := rows
	if err := json.Unmarshal([]byte(`[{"Other":[]}]`), &destination); err != nil {
		return "", err
	}
	return *field, nil // want "return may produce an empty encodingvalues.ID"
}

func RepairArrayAfterJSONDecode(valid encodingvalues.ID, data []byte) ([1]encodingvalues.ID, error) {
	values := [1]encodingvalues.ID{valid}
	if err := json.Unmarshal(data, &values); err != nil {
		return [1]encodingvalues.ID{}, err
	}
	values[0] = valid
	return values, nil
}

type checkedIDArray [1]encodingvalues.ID

func (values *checkedIDArray) UnmarshalJSON(data []byte) error {
	var decoded []encodingvalues.ID
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	if len(decoded) != len(values) {
		return errors.New("expected one ID")
	}
	values[0] = decoded[0]
	return nil
}

func JSONDecodeWithArrayHook(valid encodingvalues.ID, data []byte) (checkedIDArray, error) {
	values := checkedIDArray{valid}
	if err := json.Unmarshal(data, &values); err != nil {
		return checkedIDArray{}, err
	}
	return values, nil
}

//domain:constructors newWireID
//domain:zero-valid
//domain:serialization json
type wireID string

func newWireID(value string) wireID { return wireID(value) }

func (value *wireID) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, (*string)(value))
}

func DecodeThroughOtherPolicy() (encodingvalues.ID, error) {
	var id encodingvalues.ID
	if err := json.Unmarshal([]byte(`""`), (*wireID)(&id)); err != nil { // want "conversion uses an empty encodingvalues.ID"
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func DecodeThroughOtherPolicyOverwritesValidElement(valid encodingvalues.ID) []encodingvalues.ID {
	values := []encodingvalues.ID{valid, valid}
	if err := json.Unmarshal([]byte(`""`), (*wireID)(&values[0])); err != nil {
		return nil
	}
	return values // want "return may contain an empty encodingvalues.ID"
}

func DecodeThroughOtherPolicyKeepsDisjointElement(valid encodingvalues.ID) []encodingvalues.ID {
	values := []encodingvalues.ID{valid, valid}
	if err := json.Unmarshal([]byte(`""`), (*wireID)(&values[0])); err != nil {
		return nil
	}
	return values[1:]
}

func DecodeSameBoxedDestination(data []byte, choose bool) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var destination any
	if choose {
		destination = any(&id)
	} else {
		destination = any(&id)
	}
	if err := json.Unmarshal(data, destination); err != nil {
		return "", err
	}
	return id, nil
}

func DecodeDifferentPointerTypes(data []byte, choose bool) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var destination any = &id
	if choose {
		destination = (*string)(&id) // want "conversion uses an empty encodingvalues.ID"
	}
	if err := json.Unmarshal(data, destination); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func ScanWithAliasingAlternative(row *sql.Row, alias bool) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var other string
	var output any = &other
	if alias {
		output = (*string)(&id) // want "conversion uses an empty encodingvalues.ID"
	}
	if err := row.Scan(&id, output); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func ScanWithDisjointAlternatives(row *sql.Row, choose bool) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	var first, second string
	var output any = &first
	if choose {
		output = &second
	}
	if err := row.Scan(&id, output); err != nil {
		return "", err
	}
	return id, nil
}

func DecodeBorrowedSlot(first, second **encodingvalues.ID, data []byte) (encodingvalues.ID, error) {
	var a, b encodingvalues.ID
	*first = &a  // want "assignment stores an empty encodingvalues.ID"
	*second = &b // want "assignment stores an empty encodingvalues.ID"
	if err := json.Unmarshal(data, *first); err != nil {
		return "", err
	}
	return a, nil // want "return may produce an empty encodingvalues.ID"
}

func DecodeBorrowedSlotAfterCopy(first *[1]*encodingvalues.ID, second []*encodingvalues.ID, data []byte, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	first[0] = &id // want "assignment stores an empty encodingvalues.ID"
	copy(second, []*encodingvalues.ID{&valid})
	if err := json.Unmarshal(data, first[0]); err != nil {
		return "", err
	}
	return id, nil // want "return .* an empty encodingvalues.ID"
}

func boxRawDecodeDestination(raw *string) any { return raw }

func DecodeThroughOpaqueInterface(data []byte, valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	if err := json.Unmarshal(data, boxRawDecodeDestination((*string)(&id))); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func DecodeThroughDisjointOpaqueInterface(data []byte, valid encodingvalues.ID) (*encodingvalues.ID, error) {
	id := valid
	var raw string
	if err := json.Unmarshal(data, boxRawDecodeDestination(&raw)); err != nil {
		return nil, err
	}
	return &id, nil
}

func ScanThroughOpaqueInterface(rows *sql.Rows, valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	if err := rows.Scan(boxRawDecodeDestination((*string)(&id))); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

func ScanThroughDisjointOpaqueInterface(rows *sql.Rows, valid encodingvalues.ID) (*encodingvalues.ID, error) {
	id := valid
	var raw string
	if err := rows.Scan(boxRawDecodeDestination(&raw)); err != nil {
		return nil, err
	}
	return &id, nil
}

func DecodePrivateSlots(data []byte) (encodingvalues.ID, error) {
	var a, b encodingvalues.ID
	first, second := new(*encodingvalues.ID), new(*encodingvalues.ID)
	*first = &a
	*second = &b
	if err := json.Unmarshal(data, *first); err != nil {
		return "", err
	}
	return a, nil
}

func DecodeAfterHandoff(data []byte) (encodingvalues.ID, error) {
	var a, b encodingvalues.ID
	slots := []*encodingvalues.ID{&a}
	done := make(chan struct{})
	go func(target []*encodingvalues.ID, next *encodingvalues.ID) {
		target[0] = next
		close(done)
	}(slots, &b) // want "argument contains an empty encodingvalues.ID" "argument is an empty encodingvalues.ID"
	<-done
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return a, nil // want "return may produce an empty encodingvalues.ID"
}

func replaceSlot(slots []*encodingvalues.ID, next *encodingvalues.ID) {
	slots[0] = next
}

func slotCount(slots []*encodingvalues.ID) int { return len(slots) }

func DecodeAfterReplacedSlot(data []byte, a, b encodingvalues.ID) (encodingvalues.ID, error) {
	slots := [1]*encodingvalues.ID{&a}
	replaceSlot(slots[:], &b)
	a = ""
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return a, nil // want "return may produce an empty encodingvalues.ID"
}

func DecodeAfterDisjointSlotWrite(data []byte, a, b, c encodingvalues.ID) (encodingvalues.ID, error) {
	slots := [2]*encodingvalues.ID{&a, &b}
	replaceSlot(slots[1:], &c)
	a = ""
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return a, nil
}

func DecodeAfterReadOnlySlotUse(data []byte, a encodingvalues.ID) (encodingvalues.ID, error) {
	slots := [1]*encodingvalues.ID{&a}
	_ = slotCount(slots[:])
	a = ""
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return a, nil
}

func DecodeAfterMergedSlotWrite(data []byte, otherSlot bool) (encodingvalues.ID, error) {
	var a, b encodingvalues.ID
	slots := []*encodingvalues.ID{&a, &b}
	slot := &slots[0]
	if otherSlot {
		slot = &slots[1]
	}
	*slot = &b
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return a, nil // want "return .*empty encodingvalues.ID"
}

func DecodeAfterDisjointMergedSlotWrite(data []byte, otherSlot bool) (encodingvalues.ID, error) {
	var a, b, c encodingvalues.ID
	slots := []*encodingvalues.ID{&a, &b, &b}
	slot := &slots[1]
	if otherSlot {
		slot = &slots[2]
	}
	*slot = &c
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return a, nil
}

func DecodeThroughBoxedPointer(valid encodingvalues.ID) []encodingvalues.ID {
	values := []encodingvalues.ID{valid}
	var out any = (*string)(&values[0])
	if err := json.Unmarshal([]byte(`""`), &out); err != nil {
		return nil
	}
	return values // want "return may contain an empty encodingvalues.ID"
}

func DecodeReplacesBoxedValue(valid encodingvalues.ID) []encodingvalues.ID {
	values := []encodingvalues.ID{valid}
	var out any = string(values[0])
	if err := json.Unmarshal([]byte(`""`), &out); err != nil {
		return nil
	}
	return values
}

func DecodeMayReplaceBoxedPointer() (encodingvalues.ID, error) {
	var value encodingvalues.ID
	var out any = &value
	if err := json.Unmarshal([]byte(`null`), &out); err != nil {
		return "", err
	}
	return value, nil // want "return .*empty encodingvalues.ID"
}

var escapedSlots *[1]*encodingvalues.ID
var replacementID *encodingvalues.ID

func resetEscapedSlots() {
	if escapedSlots != nil {
		escapedSlots[0] = replacementID
	}
}

func DecodeThroughGloballyReboundSlot(data []byte, valid encodingvalues.ID) (encodingvalues.ID, error) {
	id := valid
	slots := [1]*encodingvalues.ID{&id}
	escapedSlots = &slots
	replacementID = &valid
	resetEscapedSlots()
	id = ""
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return id, nil // want "return .* an empty encodingvalues.ID"
}

func keepSlotUnchanged() {}

func DecodeAfterSelectedClosure(data []byte, valid encodingvalues.ID, replace bool) (encodingvalues.ID, error) {
	id := valid
	slots := [1]*encodingvalues.ID{&id}
	write := keepSlotUnchanged
	if replace {
		write = func() { slots[0] = &valid }
	}
	write()
	id = ""
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return id, nil // want "return may produce an empty encodingvalues.ID"
}

var escapedSibling **encodingvalues.ID

func replaceEscapedSibling(next *encodingvalues.ID) { *escapedSibling = next }

func DecodeWithPublishedSibling(data []byte, valid encodingvalues.ID) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [2]*encodingvalues.ID{&id, &valid}
	escapedSibling = &slots[1]
	replaceEscapedSibling(&valid)
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	return id, nil
}

func DecodeBeforePublishingSlot(data []byte) (encodingvalues.ID, error) {
	var id encodingvalues.ID
	slots := [1]*encodingvalues.ID{&id}
	resetEscapedSlots()
	if err := json.Unmarshal(data, slots[0]); err != nil {
		return "", err
	}
	escapedSlots = &slots
	return id, nil
}
