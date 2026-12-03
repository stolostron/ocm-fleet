package serialization

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"encodingvalues"
)

var initializerBytes, initializerError = json.Marshal(&struct{ Payload any }{Payload: encodingvalues.NewUnsupported("fixture")}) // want "Payload.*does not declare json serialization"

var closureBytes, closureError = func() ([]byte, error) {
	return json.Marshal(&struct{ Payload any }{Payload: encodingvalues.NewUnsupported("fixture")}) // want "Payload.*does not declare json serialization"
}()

func DecodeProtectedByteSlice(data []byte, decoder *json.Decoder) {
	var levels []encodingvalues.ByteLevel
	json.Unmarshal(data, &levels) // want "default JSON decoding.*encodingvalues.ByteLevel"
	decoder.Decode(&levels)       // want "default JSON decoding.*encodingvalues.ByteLevel"
	var boxed any = &levels
	json.Unmarshal(data, boxed) // want "default JSON decoding.*encodingvalues.ByteLevel"
	var nested struct{ Levels []encodingvalues.ByteLevel }
	json.Unmarshal(data, &nested) // want "Levels.*default JSON decoding.*encodingvalues.ByteLevel"
	var bytes []byte
	json.Unmarshal(data, &bytes)
	decoder.Decode(&bytes)
	var checked encodingvalues.ByteLevels
	json.Unmarshal(data, &checked)
	decoder.Decode(&checked)
}

type PromotedEncoder struct {
	encodingvalues.ID
	Other encodingvalues.Unsupported
}

func EncodeSelectedReceiver(value PromotedEncoder) {
	json.Marshal(value) // want "Other.*does not declare json serialization"
	value.MarshalJSON()
	PromotedEncoder.MarshalJSON(value)
	saved := PromotedEncoder.MarshalJSON
	saved(value)
}

func DecodeBoxedValue(value encodingvalues.Unsupported) {
	var replaced any = value
	json.Unmarshal(nil, &replaced)
	var nilPointer any = (*encodingvalues.Unsupported)(nil)
	json.Unmarshal([]byte("\"ok\""), &nilPointer)
	var followed any = &value
	json.Unmarshal(nil, &followed) // want "does not declare json serialization"
	json.Marshal(&replaced)        // want "does not declare json serialization"
}

func DecodeDefinedPointer(data []byte, id encodingvalues.ID, decoder *json.Decoder) {
	type plainPointer *string
	var plain string
	json.Unmarshal(data, plainPointer(&plain))
	json.Unmarshal(data, &id)
	json.Unmarshal(data, encodingvalues.IDPointerAlias(&id))
	json.Unmarshal(data, encodingvalues.IDPointer(&id)) // want "default JSON decoding can bypass encodingvalues.ID validation through a defined pointer"
	type layeredPointer **encodingvalues.ID
	var ordinary *encodingvalues.ID
	json.Unmarshal(data, layeredPointer(&ordinary))
	boxed := any(encodingvalues.IDPointer(&id))
	decoder.Decode(boxed) // want "default JSON decoding can bypass encodingvalues.ID validation through a defined pointer"
	json.Marshal(encodingvalues.IDPointer(&id))
}

func ScanDefinedPointers(row *sql.Row, rows *sql.Rows, id encodingvalues.ID) {
	row.Scan(&id)
	row.Scan(encodingvalues.IDPointerAlias(&id))
	row.Scan(encodingvalues.IDPointer(&id)) // want "SQL Scan can bypass encodingvalues.ID validation through a defined pointer"
	box := any(encodingvalues.IDPointer(&id))
	rows.Scan(box) // want "SQL Scan can bypass encodingvalues.ID validation through a defined pointer"
	scanCustomPointer(encodingvalues.IDPointer(&id))
}

//domain:boundary sql decode=destination
func scanCustomPointer(destination encodingvalues.IDPointer) error {
	return (*encodingvalues.ID)(destination).Scan("valid")
}

func ScanReplacesInterface(row *sql.Row, rows *sql.Rows, bad encodingvalues.Unsupported) {
	destination := any(bad)
	row.Scan(&destination)
	destination = bad
	rows.Scan(&destination)
	row.Scan(&bad) // want "encodingvalues.Unsupported does not declare sql serialization"
	destination = bad
	scanCustomInterface(&destination) // want "encodingvalues.Unsupported does not declare sql serialization"
}

type scanBox any

func ScanReplacesDefinedInterface(row *sql.Row, rows *sql.Rows, bad encodingvalues.Unsupported) {
	var destination scanBox = bad
	row.Scan(&destination)
	destination = bad
	rows.Scan(&destination)
}

//domain:boundary sql decode=destination
func scanCustomInterface(destination *any) error {
	if scanner, ok := (*destination).(sql.Scanner); ok {
		return scanner.Scan("valid")
	}
	*destination = "valid"
	return nil
}

func EncodeBoxedArrayElement(bad encodingvalues.Unsupported) {
	json.Marshal(([1]any{bad})[0]) // want "does not declare json serialization"
	json.Marshal(([2]any{bad, "plain"})[1])
}

func EncodeAssertedMarshaler(bad encodingvalues.Unsupported, valid encodingvalues.ID) {
	box := any(bad)
	json.Marshal(box.(json.Marshaler)) // want "encodingvalues.Unsupported does not declare json serialization"
	if payload, ok := box.(json.Marshaler); ok {
		json.Marshal(payload) // want "encodingvalues.Unsupported does not declare json serialization"
	}
	if payload, ok := box.(json.Unmarshaler); ok {
		json.Marshal(payload)
	}
	json.Marshal(any(valid).(json.Marshaler))
}

func EncodeAssertedMarshalerAfterInterfaceConversion(bad encodingvalues.Unsupported, valid encodingvalues.ID) {
	type box any
	var payload any = bad
	json.Marshal(box(payload).(json.Marshaler)) // want "encodingvalues.Unsupported does not declare json serialization"
	if value, ok := box(payload).(json.Unmarshaler); ok {
		json.Marshal(value)
	}
	payload = valid
	json.Marshal(box(payload).(json.Marshaler))
}

func EncodeAssertedAlternative(bad encodingvalues.Unsupported, choose bool) {
	var payload any = "plain"
	if choose {
		payload = bad
	}
	if value, ok := payload.(json.Marshaler); ok {
		json.Marshal(value) // want "encodingvalues.Unsupported does not declare json serialization"
	}
	if value, ok := payload.(json.Unmarshaler); ok {
		json.Marshal(value)
	}
}

func EncodeMergedEnvelopeField(bad encodingvalues.Unsupported, choose bool) {
	type envelope struct{ Payload any }
	value := envelope{Payload: "plain"}
	if choose {
		value = envelope{Payload: bad}
	}
	json.Marshal(value.Payload) // want "encodingvalues.Unsupported does not declare json serialization"
	value = envelope{Payload: string(bad)}
	json.Marshal(value.Payload)
}

func EncodeBoxedFieldOfArrayCopy(bad encodingvalues.Unsupported) {
	type item struct{ Payload any }
	type rows [2]item
	items := [2]item{{Payload: bad}, {Payload: "plain"}}
	json.Marshal(rows(items)[0].Payload) // want "encodingvalues.Unsupported does not declare json serialization"
	json.Marshal(rows(items)[1].Payload)
}

func EncodeBorrowedSlice(values []any, bad encodingvalues.Unsupported) {
	values[0] = bad
	json.Marshal(values) // want "encodingvalues.Unsupported does not declare json serialization"
	values[0] = "replacement"
	json.Marshal(values)
}

func EncodeBorrowedArray(values *[1]any, bad encodingvalues.Unsupported) {
	values[0] = bad
	json.Marshal(values[:]) // want "encodingvalues.Unsupported does not declare json serialization"
	values[0] = "replacement"
	json.Marshal(values[:])
}

//domain:constructors newEmbeddedName
//domain:serialization json
type embeddedName struct{ Name string }

func newEmbeddedName(name string) embeddedName { return embeddedName{Name: name} }

func (value embeddedName) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct{ Name string }{Name: value.Name})
}

func (value *embeddedName) UnmarshalJSON(data []byte) error {
	var dto struct{ Name string }
	if err := json.Unmarshal(data, &dto); err != nil {
		return err
	}
	if dto.Name == "" {
		return errors.New("missing name")
	}
	*value = newEmbeddedName(dto.Name)
	return nil
}

//domain:constructors newEmbeddedCode
//domain:serialization json
type embeddedCode struct{ Code string }

func newEmbeddedCode(code string) embeddedCode { return embeddedCode{Code: code} }

func (value embeddedCode) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct{ Code string }{Code: value.Code})
}

func (value *embeddedCode) UnmarshalJSON(data []byte) error {
	var dto struct{ Code string }
	if err := json.Unmarshal(data, &dto); err != nil {
		return err
	}
	if dto.Code == "" {
		return errors.New("missing code")
	}
	*value = newEmbeddedCode(dto.Code)
	return nil
}

type defaultEmbeddedEnvelope struct {
	embeddedName
	embeddedCode
}

func DecodeThroughProtectedEmbeddedField(data []byte, envelope *defaultEmbeddedEnvelope) error {
	json.Marshal(envelope)
	return json.Unmarshal(data, envelope) // want "embeddedName.*default JSON decoding can bypass the decoder"
}

func DecodeThroughNamedField(data []byte, envelope *struct{ Name embeddedName }) error {
	return json.Unmarshal(data, envelope)
}

type checkedEmbeddedEnvelope struct {
	embeddedName
	embeddedCode
}

func (envelope *checkedEmbeddedEnvelope) UnmarshalJSON(data []byte) error {
	var dto struct {
		Name embeddedName
		Code embeddedCode
	}
	if err := json.Unmarshal(data, &dto); err != nil {
		return err
	}
	*envelope = checkedEmbeddedEnvelope{embeddedName: dto.Name, embeddedCode: dto.Code}
	return nil
}

func DecodeThroughEnvelopeDecoder(data []byte, envelope *checkedEmbeddedEnvelope) error {
	return json.Unmarshal(data, envelope)
}

func EncodeStoredGenericSliceResult(bad encodingvalues.Unsupported) {
	values := freshSlice[any](1)
	values[0] = bad
	json.Marshal(values) // want "does not declare json serialization"
	values[0] = "plain"
	json.Marshal(values)
}

func EncodeStoredGenericTupleResult(bad encodingvalues.Unsupported) {
	values, err := freshSliceWithStatus[any](1)
	if err != nil {
		return
	}
	values[0] = bad
	json.Marshal(values) // want "does not declare json serialization"
}

func freshSlice[T any](length int) []T { return make([]T, length) }

func freshSliceWithStatus[T any](length int) ([]T, error) { return make([]T, length), nil }

func JSONCodecForEmptyArray(data []byte, value encodingvalues.Unsupported) {
	var empty [0]encodingvalues.Unsupported
	json.Marshal(empty)
	json.Unmarshal(data, &empty)
	json.Marshal([1]encodingvalues.Unsupported{value}) // want "does not declare json serialization"
	var full [1]encodingvalues.Unsupported
	json.Unmarshal(data, &full) // want "does not declare json serialization"
	encodeArrayLength(empty)    // want "does not declare json serialization"
}

//domain:constructors newZeroJSONID
//domain:zero-valid
//domain:serialization json
type zeroJSONID string

func newZeroJSONID(raw string) zeroJSONID { return zeroJSONID(raw) }

func (value *zeroJSONID) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, (*string)(value))
}

type checkedIDs [1]encodingvalues.ID

func (values *checkedIDs) UnmarshalJSON(data []byte) error {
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

func JSONDefaultArrayDecode(data []byte, decoder *json.Decoder, valid encodingvalues.ID) {
	values := [1]encodingvalues.ID{valid}
	json.Unmarshal(data, &values) // want "default JSON decoding can clear required array elements of type encodingvalues.ID"
	decoder.Decode(&values) // want "default JSON decoding can clear required array elements of type encodingvalues.ID"
	json.Marshal(values)
	json.Unmarshal(data, new([0]encodingvalues.ID))
	json.Unmarshal(data, new([1]*encodingvalues.ID))
	json.Unmarshal(data, new([1]zeroJSONID))
	json.Unmarshal(data, new(checkedIDs))
}

type rowWithRequiredID struct{ ID encodingvalues.ID }

func JSONDefaultArrayDecodeWithInlineFields(data []byte, decoder *json.Decoder, valid encodingvalues.ID) {
	json.Unmarshal(data, new([1]rowWithRequiredID)) // want "at path ID: default JSON decoding can clear required array elements of type encodingvalues.ID"
	var hidden [1]struct {
		Rows [2]rowWithRequiredID `json:"-"`
	}
	decoder.Decode(&hidden) // want "at path Rows\\[0\\].ID: default JSON decoding can clear required array elements of type encodingvalues.ID"
	json.Marshal([1]rowWithRequiredID{{ID: valid}})
	json.Unmarshal(data, new([0]rowWithRequiredID))
	json.Unmarshal(data, new([1]*rowWithRequiredID))
	json.Unmarshal(data, new([1]struct{ ID *encodingvalues.ID }))
}

//domain:boundary json encode=value
func encodeArrayLength(value [0]encodingvalues.Unsupported) ([]byte, error) {
	return json.Marshal(struct{ Length int }{Length: len(value)})
}

func EncodeWithoutSQLValue(db *sql.DB, value encodingvalues.ScanOnly) {
	db.Exec("SELECT ?", value) // want "does not declare sql serialization"
}

//domain:boundary json encode=mapping
func encodeLevelEntries(mapping map[encodingvalues.ByteLevel]bool) ([]byte, error) {
	type entry struct {
		Level encodingvalues.ByteLevel
		Value bool
	}
	entries := make([]entry, 0, len(mapping))
	for level, value := range mapping {
		entries = append(entries, entry{Level: level, Value: value})
	}
	return json.Marshal(entries)
}

func CustomJSONMapTraversal(mapping map[encodingvalues.ByteLevel]bool) {
	encodeLevelEntries(mapping)
	json.Marshal(mapping) // want "key.*encodingvalues.ByteLevel does not declare text serialization"
}

type pointerHook struct {
	Value encodingvalues.Unsupported `json:"-"`
}

func (value *pointerHook) MarshalJSON() ([]byte, error) {
	return json.Marshal(string(value.Value))
}

type boxedHook struct {
	Value any `json:"-"`
}

func (value *boxedHook) MarshalJSON() ([]byte, error) {
	return json.Marshal(value.Value)
}

type embeddedHookField struct {
	Child pointerHook
}

func EncodeHookFields(value encodingvalues.Unsupported) {
	typed := pointerHook{Value: value}
	json.Marshal(&typed) // want "Value.*does not declare json serialization"
	json.Marshal(typed)
	json.Marshal([]pointerHook{typed}) // want "Value.*does not declare json serialization"
	json.Marshal(map[string]pointerHook{"key": typed})
	json.Marshal(struct{ *embeddedHookField }{&embeddedHookField{Child: typed}}) // want "Child.Value.*does not declare json serialization"
	json.Unmarshal(nil, &typed)

	boxed := boxedHook{Value: value}
	json.Marshal(&boxed) // want "Value.*does not declare json serialization"
	json.Marshal(boxed)
}

type customEnvelope struct {
	Hidden encodingvalues.Unsupported `json:"-"`
}

type customBox struct {
	Hidden any `json:"-"`
}

//domain:boundary json encode=value
func encodeHidden(value customEnvelope) ([]byte, error) {
	return json.Marshal(string(value.Hidden))
}

//domain:boundary json encode=value
func encodeHiddenBox(value customBox) ([]byte, error) {
	return json.Marshal(value.Hidden)
}

func EncodeHiddenFields(bad encodingvalues.Unsupported, encoder *json.Encoder) {
	typed := customEnvelope{Hidden: bad}
	boxed := customBox{Hidden: bad}
	encodeHidden(typed)    // want "Hidden.*does not declare json serialization"
	encodeHiddenBox(boxed) // want "Hidden.*does not declare json serialization"
	json.Marshal(typed)
	json.Marshal(boxed)
	encoder.Encode(typed)
	encoder.Encode(boxed)
	json.Unmarshal(nil, &typed)
}

type jsonRestore struct {
	Hidden encodingvalues.Unsupported `json:"-"`
}

func (value *jsonRestore) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	value.Hidden = encodingvalues.NewUnsupported(raw)
	return nil
}

type boxedJSONRestore struct {
	Hidden any `json:"-"`
}

func (value *boxedJSONRestore) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if _, ok := value.Hidden.(encodingvalues.Unsupported); ok {
		value.Hidden = encodingvalues.NewUnsupported(raw)
	}
	return nil
}

func DecodeHookFields(data []byte, bad encodingvalues.Unsupported, decoder *json.Decoder) {
	var typed jsonRestore
	json.Unmarshal(data, &typed) // want "Hidden.*does not declare json serialization"
	boxed := boxedJSONRestore{Hidden: bad}
	decoder.Decode(&boxed) // want "Hidden.*does not declare json serialization"
	plain := customBox{Hidden: bad}
	decoder.Decode(&plain)
}

type textRestore struct {
	Hidden encodingvalues.Unsupported `json:"-"`
}

func (value *textRestore) UnmarshalText(data []byte) error {
	value.Hidden = encodingvalues.NewUnsupported(string(data))
	return nil
}

type boxedTextRestore struct {
	Hidden any `json:"-"`
}

func (value *boxedTextRestore) UnmarshalText(data []byte) error {
	if _, ok := value.Hidden.(encodingvalues.Unsupported); ok {
		value.Hidden = encodingvalues.NewUnsupported(string(data))
	}
	return nil
}

func DecodeThroughTextHooks(bad encodingvalues.Unsupported, decoder *json.Decoder) {
	var typed textRestore
	json.Unmarshal([]byte(`"restored"`), &typed) // want "Hidden.*does not declare json serialization"
	boxed := boxedTextRestore{Hidden: bad}
	decoder.Decode(&boxed) // want "Hidden.*does not declare json serialization"
	var plain customEnvelope
	json.Unmarshal([]byte(`{}`), &plain)
}

//domain:constructors newJSONFirstKey
//domain:serialization text
type jsonFirstKey int

func newJSONFirstKey(n int) jsonFirstKey { return jsonFirstKey(n) }

func (key jsonFirstKey) MarshalText() ([]byte, error) { return []byte(strconv.Itoa(int(key))), nil }

func (key *jsonFirstKey) UnmarshalText(data []byte) error {
	n, err := strconv.Atoi(string(data))
	if err != nil {
		return err
	}
	*key = newJSONFirstKey(n)
	return nil
}

func (*jsonFirstKey) UnmarshalJSON([]byte) error { return nil }

//domain:constructors newTextMapKey
//domain:serialization text
type textMapKey int

func newTextMapKey(n int) textMapKey { return textMapKey(n) }

func (key textMapKey) MarshalText() ([]byte, error) { return []byte(strconv.Itoa(int(key))), nil }

func (key *textMapKey) UnmarshalText(data []byte) error {
	n, err := strconv.Atoi(string(data))
	if err != nil {
		return err
	}
	*key = newTextMapKey(n)
	return nil
}

func DecodeJSONMapKeys() {
	data := []byte(`{"1":true}`)
	var jsonFirst map[jsonFirstKey]bool
	json.Unmarshal(data, &jsonFirst) // want "at path \\[key\\]: .*does not declare json serialization"
	json.Marshal(jsonFirst)
	var textOnly map[textMapKey]bool
	json.Unmarshal(data, &textOnly)
}

func EncodeBoxedFieldSelector(bad encodingvalues.Unsupported) {
	json.Marshal((struct{ Payload any }{Payload: bad}).Payload) // want "does not declare json serialization"
	json.Marshal((struct{ Payload any }{Payload: "ok"}).Payload)
}

func EncodeGuardedBoxedField(bad encodingvalues.Unsupported, chooseBad bool) {
	envelope := struct{ Payload any }{Payload: 1}
	if chooseBad {
		envelope = struct{ Payload any }{Payload: bad}
	}
	if !chooseBad {
		json.Marshal(envelope.Payload)
	}
	json.Marshal(envelope.Payload) // want "encodingvalues.Unsupported does not declare json serialization"
}

func EncodeGuardedStoredField(bad encodingvalues.Unsupported, chooseBad bool) {
	envelope := struct{ Payload any }{Payload: 1}
	if chooseBad {
		envelope.Payload = bad
	}
	if !chooseBad {
		json.Marshal(envelope.Payload)
	}
	json.Marshal(envelope.Payload) // want "encodingvalues.Unsupported does not declare json serialization"
}

func EncodeGuardedBox(bad encodingvalues.Unsupported, chooseBad bool) {
	var payload any = 1
	if chooseBad {
		payload = bad
	}
	if !chooseBad {
		json.Marshal(payload)
	}
	json.Marshal(payload) // want "encodingvalues.Unsupported does not declare json serialization"
}

type privateValue struct{ hidden encodingvalues.Unsupported }
type privateBox struct{ hidden any }

//domain:boundary text encode=value
func encodePrivateText(value privateValue) string { return string(value.hidden) }

//domain:boundary text encode=value
func encodePrivateTextBox(value privateBox) string {
	return string(value.hidden.(encodingvalues.Unsupported))
}

//domain:boundary sql encode=value
func encodePrivateSQL(value privateValue) string { return string(value.hidden) }

//domain:boundary sql encode=value
func encodePrivateSQLBox(value privateBox) string {
	return string(value.hidden.(encodingvalues.Unsupported))
}

func EncodePrivateFields(bad encodingvalues.Unsupported) {
	typed := privateValue{hidden: bad}
	boxed := privateBox{hidden: bad}
	encodePrivateText(typed)    // want "hidden.*does not declare text serialization"
	encodePrivateTextBox(boxed) // want "hidden.*does not declare text serialization"
	encodePrivateSQL(typed)     // want "hidden.*does not declare sql serialization"
	encodePrivateSQLBox(boxed)  // want "hidden.*does not declare sql serialization"
	json.Marshal(typed)
	json.Marshal(boxed)
}

func EncodeShiftedBoxedSlice(bad encodingvalues.Unsupported, index int) {
	values := []any{"valid", bad}
	json.Marshal(values[index:index][:1]) // want "does not declare json serialization"
	json.Marshal(values[:1])
	json.Marshal(values[index:index])
}

type Box any

func EncodeConvertedBox(value encodingvalues.Unsupported) {
	box := Box(value)
	json.Marshal(box) // want "does not declare json serialization"
}

type DecodeHook struct{}

func (*DecodeHook) UnmarshalJSON([]byte) error { return nil }

func UnnamedNestedValue(data []byte) error {
	var envelope struct {
		Inner struct {
			DecodeHook
			Hidden encodingvalues.Unsupported `json:"-"`
		}
	}
	return json.Unmarshal(data, &envelope)
}

func UnnamedPointer(data []byte) error {
	var inner struct {
		DecodeHook
		Hidden encodingvalues.Unsupported `json:"-"`
	}
	return json.Unmarshal(data, &inner) // want "does not declare json serialization"
}
