// Package presenceflow exercises explicit boolean presence contracts.
package presenceflow

import (
	"errors"
	"fmt"
	"iter"
	"testing"
)

//domain:constructors NewID
type ID string

func NewID(raw string) ID {
	if raw == "" {
		panic("empty identifier")
	}
	return ID(raw)
}

//domain:constructors NewTotal
//domain:zero-valid
type Total int

func NewTotal(raw int) Total { return Total(raw) }

type Record struct{ ID ID }

type Registry map[string]ID

type Provider interface {
	//domain:presence
	Lookup(string) (ID, bool, error)
}

type EmbeddedProvider interface{ Provider }

type Creator interface {
	Lookup(string) (ID, bool, error)
}

func Use(ID)           {}
func UseRecord(Record) {}
func UsePointer(*ID)   {}
func UseAny(any)       {}
func UseSlice([]ID)    {}
func UseTotal(Total)   {}

//domain:presence
func Lookup(found bool) (ID, bool) {
	if !found {
		return "", false
	}
	return NewID("present"), true
}

//domain:presence
func LookupError(found bool, err error) (ID, bool, error) {
	if err != nil {
		return "", true, err
	}
	if !found {
		return "", false, nil
	}
	return NewID("present"), true, nil
}

func DropPresence(found bool, err error) (ID, error) {
	id, _, err := LookupError(found, err)
	return id, err // want "(?s)reason: unchecked-presence.*operation: return"
}

func DefaultMissing(found bool, err error, fallback ID) (ID, error) {
	id, ok, err := LookupError(found, err)
	if err != nil {
		return "", err
	}
	if !ok {
		return fallback, nil
	}
	return id, nil
}

//domain:presence
func LookupGenericError[T any](value T, found bool, err error) (T, bool, error) {
	if err != nil {
		var zero T
		return zero, true, err
	}
	if !found {
		var zero T
		return zero, false, nil
	}
	return value, true, nil
}

func DropGenericPresence[T any](value T, found bool, err error) (T, error) {
	v, _, err := LookupGenericError(value, found, err)
	return v, err
}

func RelayGenericDrop[T any](value T, found bool, err error) (T, error) {
	return DropGenericPresence(value, found, err)
}

func RelayBoundDrop[T any](value T, found bool, err error) (T, error) {
	v, failure := DropGenericPresence(value, found, err)
	return v, failure
}

func RelayNamedDrop[T any](value T, found bool, err error) (v T, failure error) {
	v, failure = DropGenericPresence(value, found, err)
	return
}

func ReplaceBoundDrop[T any](value T, found bool, err error) (T, error) {
	v, failure := DropGenericPresence(value, found, err)
	v = value
	return v, failure
}

type ResultBox[T any] struct {
	Context ID
	Value   T
}

func DropIntoConcreteBox(found bool, err error, context ID) (ResultBox[ID], error) {
	v, _, err := LookupError(found, err)
	return ResultBox[ID]{Context: context, Value: v}, err // want "(?s)reason: unchecked-presence.*operation: return.*path: \"Value\""
}

func DropIntoResultBox[T any](value T, found bool, err error, context ID) (ResultBox[T], error) {
	v, _, err := LookupGenericError(value, found, err)
	return ResultBox[T]{Context: context, Value: v}, err
}

func RelayResultBox[T any](value T, found bool, err error, context ID) (ResultBox[T], error) {
	return DropIntoResultBox(value, found, err, context)
}

func RelayBoundBox[T any](value T, found bool, err error, context ID) (ResultBox[T], error) {
	var box, failure = DropIntoResultBox(value, found, err, context)
	return box, failure
}

func DropIntoAssembledBox[T any](value T, found bool, err error, context ID) (ResultBox[T], error) {
	v, _, err := LookupGenericError(value, found, err)
	var box ResultBox[T]
	box.Value = v
	box.Context = context
	return box, err
}

func RepairAssembledBox[T any](value T, found bool, err error, context ID) (ResultBox[T], error) {
	box, err := DropIntoResultBox(value, found, err, context)
	box.Value = value
	return box, err
}

func DropIntoLocalBox[T any](value T, found bool, err error, context ID) (ResultBox[T], error) {
	v, _, err := LookupGenericError(value, found, err)
	box := ResultBox[T]{context, v}
	forwarded := box
	return forwarded, err
}

func DefaultMissingInBox[T any](value T, found bool, err error, context ID) (ResultBox[T], error) {
	v, present, err := LookupGenericError(value, found, err)
	if !present {
		v = value
	}
	return ResultBox[T]{Context: context, Value: v}, err
}

//domain:presence
func ForwardBoxStatuses[T any](value T, found bool, err error, context ID) (ResultBox[T], bool, error) {
	v, present, err := LookupGenericError(value, found, err)
	return ResultBox[T]{Context: context, Value: v}, present, err
}

//domain:presence
func DropGenericError[T any](value T, found bool, err error) (T, bool) {
	v, present, _ := LookupGenericError(value, found, err)
	return v, present
}

//domain:presence
func ForwardGenericStatuses[T any](value T, found bool, err error) (T, bool, error) {
	v, present, err := LookupGenericError(value, found, err)
	return v, present, err
}

//domain:presence
func ForwardCopiedFlag[T any](value T, found bool, err error) (T, bool, error) {
	v, present, err := LookupGenericError(value, found, err)
	copyOfPresent := present
	return v, copyOfPresent, err
}

//domain:presence
func ForwardCopiedError[T any](value T, found bool, err error) (T, bool, error) {
	v, present, err := LookupGenericError(value, found, err)
	var copyOfError = err
	return v, present, copyOfError
}

//domain:presence
func ForwardReplacedFlag[T any](value T, found bool, err error, replace bool) (T, bool, error) {
	v, present, err := LookupGenericError(value, found, err)
	copyOfPresent := present
	if replace {
		copyOfPresent = true
	}
	return v, copyOfPresent, err
}

func CheckCopiedFlag[T any](value T, found bool, err error) (T, error) {
	v, present, err := LookupGenericError(value, found, err)
	copyOfPresent := present
	if !copyOfPresent {
		return value, err
	}
	return v, err
}

//domain:presence
func (r Registry) Lookup(key string) (ID, bool, error) {
	id, ok := r[key]
	return id, ok, nil
}

//domain:presence
func MissingNamedResult() (id ID, ok bool) { return }

//domain:presence
func InvalidPresent() (ID, bool) {
	return "", true // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: return"
}

//domain:presence
func InvalidSuccess() (ID, bool, error) {
	return "", true, nil // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: return"
}

//domain:presence
func UnknownPresence(found bool) (ID, bool) {
	return "", found // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: return"
}

//domain:presence
func UnknownError(err error) (ID, bool, error) {
	return "", true, err // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: return"
}

//domain:presence
func CompositeMissing() (Record, bool) { return Record{}, false }

//domain:presence
func CompositePresent() (Record, bool) {
	return Record{}, true // want "(?s)rule: domainzero[.]invalid-zero.*path: \"ID\""
}

//domain:presence
func PointerMissing() (*ID, bool) {
	var id ID
	return &id, false
}

//domain:presence
func PointerPresent() (*ID, bool) {
	var id ID
	return &id, true // want "(?s)rule: domainzero[.]invalid-zero.*operation: return"
}

//domain:presence
func BoxedMissing() (any, bool) { return ID(""), false }

//domain:presence
func BoxedPresent() (any, bool) {
	return ID(""), true // want "(?s)rule: domainzero[.]invalid-zero.*operation: return"
}

//domain:presence
func BoxedLookup(value ID, found bool) (any, bool) {
	if found {
		return value, true
	}
	return nil, false
}

//domain:presence
func SliceMissing() ([]ID, bool) { return make([]ID, 1), false }

func UnmarkedMissing() (ID, bool) {
	return "", false // want "(?s)rule: domainzero[.]invalid-zero.*operation: return"
}

//domain:presence extra
func InvalidDirective() (ID, bool) { // want "use domain:presence once, without arguments"
	return "", false // want "(?s)rule: domainzero[.]invalid-zero.*operation: return"
}

//domain:presence
func NestedClosure() (ID, bool) {
	lookup := func() (ID, bool) {
		return "", false // want "(?s)rule: domainzero[.]invalid-zero.*operation: return"
	}
	return lookup()
}

func GetOrCreate() (ID, bool, error) { return NewID("existing"), false, nil }

func OtherBooleanMeaning() {
	id, _, err := GetOrCreate()
	if err == nil {
		Use(id)
	}
}

func Checked(found bool) {
	id, ok := Lookup(found)
	if ok {
		Use(id)
	}
}

func CheckedEarlyReturn(found bool) {
	id, ok := Lookup(found)
	if !ok {
		return
	}
	Use(id)
}

func CheckedCopiedFlag(found bool) {
	id, ok := Lookup(found)
	present := ok
	if present == true {
		Use(id)
	}
}

func FunctionAlias(found bool) {
	lookup := Lookup
	id, ok := lookup(found)
	if ok {
		Use(id)
	}
}

func UncheckedFunctionAlias(found bool) {
	lookup := Lookup
	id, _ := lookup(found)
	Use(id) // want "reason: unchecked-presence"
}

func CheckedFatal(test *testing.T, found bool) {
	var t testing.TB = test
	id, ok := Lookup(found)
	if !ok {
		t.Fatal("missing")
	}
	Use(id)
}

func CheckedBoth(found bool, err error) {
	id, ok, err := LookupError(found, err)
	if err == nil && ok {
		Use(id)
	}
}

func CheckedBothReversed(found bool, err error) {
	id, ok, err := LookupError(found, err)
	if ok && err == nil {
		Use(id)
	}
}

func CheckedBothEarlyReturn(found bool, err error) {
	id, ok, err := LookupError(found, err)
	if err != nil || !ok {
		return
	}
	Use(id)
}

func Unchecked(found bool) {
	id, _ := Lookup(found)
	Use(id) // want "reason: unchecked-presence"
}

func CheckedOnlyError(found bool, err error) {
	id, _, err := LookupError(found, err)
	if err == nil {
		Use(id) // want "reason: unchecked-presence"
	}
}

func CheckedOnlyPresence(found bool, err error) {
	id, ok, _ := LookupError(found, err)
	if ok {
		Use(id) // want "reason: unchecked-error"
	}
}

func UsedOnMissingPath(found bool) {
	id, ok := Lookup(found)
	if !ok {
		Use(id) // want "reason: unchecked-presence"
	}
}

func UsedAfterJoin(found bool) {
	id, ok := Lookup(found)
	if ok {
		Use(id)
	}
	Use(id) // want "reason: unchecked-presence"
}

func NonfatalCheck(t *testing.T, found bool) {
	id, ok := Lookup(found)
	if !ok {
		t.Error("missing")
	}
	Use(id) // want "reason: unchecked-presence"
}

func UnrelatedFlag(found, otherFound bool) {
	id, _ := Lookup(found)
	_, ok := Lookup(otherFound)
	if ok {
		Use(id) // want "reason: unchecked-presence"
	}
}

func ReassignedFlag(found bool) {
	id, ok := Lookup(found)
	ok = true
	if ok {
		Use(id) // want "reason: unchecked-presence"
	}
}

func ReassignedValue(found bool) {
	id, ok := Lookup(found)
	if ok {
		id = ""
		Use(id) // want "reason: zero-value"
	}
}

func WrongError(found bool, err, otherErr error) {
	id, ok, _ := LookupError(found, err)
	_, _, other := LookupError(found, otherErr)
	if ok && other == nil {
		Use(id) // want "reason: unchecked-error"
	}
}

func UncheckedComposite() {
	record, _ := CompositeMissing()
	UseRecord(record) // want "(?s)reason: unchecked-presence.*path: \"ID\""
}

func UncheckedPointer() {
	id, _ := PointerMissing()
	UsePointer(id) // want "reason: unchecked-presence"
}

func UncheckedBoxed() {
	id, _ := BoxedMissing()
	UseAny(id) // want "reason: unchecked-presence"
}

func UncheckedSlice() {
	ids, _ := SliceMissing()
	UseSlice(ids) // want "reason: unchecked-presence"
}

//domain:presence
func LookupTotal() (Total, bool) { return 0, false }

func ValidZeroNeedsNoGuard() {
	total, _ := LookupTotal()
	UseTotal(total)
}

//domain:presence
func Forward(found bool) (ID, bool) { return Lookup(found) }

//domain:presence
func ForwardError(found bool, err error) (ID, bool, error) {
	id, ok, err := LookupError(found, err)
	return id, ok, err
}

//domain:presence
func ForwardMissingFlag(found bool) (ID, bool) {
	id, _ := Lookup(found)
	return id, true // want "reason: unchecked-presence"
}

func ForwardAsRequired(found bool) ID {
	id, _ := Lookup(found)
	return id // want "reason: unchecked-presence"
}

//domain:presence
func ForwardWrongError(found bool, err error) (ID, bool, error) {
	id, ok, _ := LookupError(found, err)
	return id, ok, nil // want "reason: unchecked-error"
}

//domain:presence
func WrappedFailure(err error) (ID, bool, error) {
	if err != nil {
		return "", false, fmt.Errorf("lookup: %w", err)
	}
	return NewID("present"), true, nil
}

//domain:presence
func KnownFailure() (ID, bool, error) { return "", true, errors.New("failed") }

func wrap(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("lookup: %w", err)
}

//domain:presence
func ForwardWrapped(found bool, err error) (ID, bool, error) {
	id, ok, err := LookupError(found, err)
	return id, ok, wrap(err)
}

func ConcreteMethod(registry Registry, key string) {
	id, ok, err := registry.Lookup(key)
	if err == nil && ok {
		Use(id)
	}
}

func UncheckedConcreteMethod(registry Registry, key string) {
	id, _, err := registry.Lookup(key)
	if err == nil {
		Use(id) // want "reason: unchecked-presence"
	}
}

func MethodExpression(registry Registry, key string) {
	id, ok, err := Registry.Lookup(registry, key)
	if err == nil && ok {
		Use(id)
	}
}

func UncheckedMethodExpression(registry Registry, key string) {
	id, _, err := Registry.Lookup(registry, key)
	if err == nil {
		Use(id) // want "reason: unchecked-presence"
	}
}

func BoundMethod(registry Registry, key string) {
	lookup := registry.Lookup
	id, ok, err := lookup(key)
	if err == nil && ok {
		Use(id)
	}
}

func UncheckedBoundMethod(registry Registry, key string) {
	lookup := registry.Lookup
	id, _, err := lookup(key)
	if err == nil {
		Use(id) // want "reason: unchecked-presence"
	}
}

func InterfaceMethod(provider Provider) {
	id, ok, err := provider.Lookup("key")
	if err == nil && ok {
		Use(id)
	}
}

func UncheckedInterfaceMethod(provider Provider) {
	id, _, err := provider.Lookup("key")
	if err == nil {
		Use(id) // want "reason: unchecked-presence"
	}
}

func UncheckedEmbeddedMethod(provider EmbeddedProvider) {
	id, _, err := provider.Lookup("key")
	if err == nil {
		Use(id) // want "reason: unchecked-presence"
	}
}

func BoundInterfaceMethod(provider Provider) {
	lookup := provider.Lookup
	id, _, err := lookup("key")
	if err == nil {
		Use(id) // want "reason: unchecked-presence"
	}
}

func UnmarkedInterfaceMethod(provider Creator) {
	id, _, err := provider.Lookup("key")
	if err == nil {
		Use(id)
	}
}

//domain:presence
func ForwardInterface(provider Provider) (ID, bool, error) {
	return provider.Lookup("key")
}

//domain:presence
func IteratorMissing(values iter.Seq[int]) (ID, bool) {
	for range values {
		return "", false
	}
	return NewID("present"), true
}

//domain:presence
func IteratorInvalid(values iter.Seq[int]) (ID, bool) {
	for range values {
		return "", true // want "(?s)rule: domainzero[.]invalid-zero.*operation: return"
	}
	return NewID("present"), true
}

//domain:presence
func GenericLookup[T any](value T, found bool) (T, bool) {
	if !found {
		var zero T
		return zero, false
	}
	return value, true
}

func CheckBoxedPresence[T any](fallback T, found bool) T {
	var value T
	var status any
	value, status = GenericLookup(fallback, found)
	if status != nil {
		return value
	}
	return fallback
}

func CheckBooleanPresence[T any](fallback T, found bool) T {
	var value T
	var status bool
	value, status = GenericLookup(fallback, found)
	if status {
		return value
	}
	return fallback
}

//domain:presence
func GenericNamed[T any]() (value T, ok bool) { return }

//domain:presence
func GenericForward[T any](value T, found bool) (T, bool) {
	return GenericLookup(value, found)
}

//domain:presence
func GenericInvalid[T any]() (T, bool) {
	var zero T
	return zero, true
}

func GenericChecked(found bool) {
	id, ok := GenericLookup(NewID("present"), found)
	if ok {
		Use(id)
	}
}

func GenericUnchecked(found bool) {
	id, _ := GenericLookup(NewID("present"), found)
	Use(id) // want "reason: unchecked-presence"
}

func GenericInvalidPresent() {
	id, ok := GenericInvalid[ID]()
	if ok {
		Use(id) // want "reason: zero-value"
	}
}

func GenericForwardChecked(found bool) {
	id, ok := GenericForward(NewID("present"), found)
	if ok {
		Use(id)
	}
}

func GenericNamedUnchecked() {
	id, _ := GenericNamed[ID]()
	Use(id) // want "reason: unchecked-presence"
}

//domain:presence
func lookupWithoutError[T any](value T, found bool) (T, bool) {
	if !found {
		var empty T
		return empty, false
	}
	return value, true
}

func dropWithoutError[T any](value T, found bool) T {
	out, _ := lookupWithoutError(value, found)
	return out
}

func CheckComparedPresence[T any](value T, found bool) T {
	out, present := lookupWithoutError(value, found)
	if present == true {
		return out
	}
	return value
}

func CheckReversedPresence[T any](value T, found bool) T {
	out, present := lookupWithoutError(value, found)
	if false != present {
		return out
	}
	return value
}

func CheckCombinedStatus[T any](value T, found bool, err error) T {
	out, present, failure := LookupGenericError(value, found, err)
	if present && failure == nil {
		return out
	}
	return value
}

func CheckNestedStatus[T any](value T, found bool, err error) T {
	out, present, failure := LookupGenericError(value, found, err)
	if present {
		if failure == nil {
			return out
		}
	}
	return value
}

type ResultPair[T any] struct{ A, B T }

func DropIndependentFields[T any](value T, first, second bool) ResultPair[T] {
	a, _ := lookupWithoutError(value, first)
	b, _ := lookupWithoutError(value, second)
	if first {
		return ResultPair[T]{a, b}
	}
	return ResultPair[T]{a, b}
}

func DropIntoResultLiteral[T any](value T, found bool) ResultPair[T] {
	return ResultPair[T]{A: dropWithoutError(value, found), B: value}
}

type failureRecord[T any] struct{ Value T }

func chooseFailureRecord[T any](value T, fail bool) (failureRecord[T], error) {
	if fail {
		return failureRecord[T]{}, errors.New("failed")
	}
	return failureRecord[T]{Value: value}, nil
}

func DropStructuredFailure[T any](value T, fail bool) T {
	record, _ := chooseFailureRecord(value, fail)
	return record.Value
}

func CheckStructuredFailure[T any](value T, fail bool) T {
	record, err := chooseFailureRecord(value, fail)
	if err != nil {
		return value
	}
	return record.Value
}

type RawRecord struct{ Raw, Other string }

func clearRaw(record *RawRecord)       { record.Raw = "" }
func readRaw(record *RawRecord) string { return record.Raw }

func RestoreAfterClear[T ~string](record *RawRecord) T {
	clearRaw(record)
	return T(record.Raw)
}

func RestoreAfterRead[T ~string](record *RawRecord) T {
	_ = readRaw(record)
	return T(record.Raw)
}

func RestoreUnchangedSibling[T ~string](record *RawRecord) T {
	clearRaw(record)
	return T(record.Other)
}

func ConstructInCondition[T ~string](raw string, value T) bool {
	if T(raw) == value {
		return true
	}
	return false
}

func ObserveInCondition[T ~string](raw string, value T) bool {
	if raw == string(value) {
		return true
	}
	return false
}

func SkipConstructionInCondition[T ~string](raw string, value T) bool {
	if false && T(raw) == value {
		return true
	}
	return false
}

func RestoreAfterCallback[T ~string](record *RawRecord, edit func(*RawRecord)) T {
	clearRaw(record)
	alias := record
	edit(alias)
	return T(record.Raw)
}

func RestoreAfterUnrelatedCallback[T ~string](record *RawRecord, observe func(string)) T {
	clearRaw(record)
	observe(record.Raw)
	return T(record.Raw)
}

func RestoreAfterResetFollowingCallback[T ~string](record *RawRecord, edit func(*RawRecord)) T {
	clearRaw(record)
	edit(record)
	clearRaw(record)
	return T(record.Raw)
}

func RestoreAfterCallbackWithoutZero[T ~string](record *RawRecord, edit func(*RawRecord)) T {
	edit(record)
	return T(record.Raw)
}

func ConstructInPredicate[T ~string](raw string, value T) bool {
	return T(raw) == value
}

func ObserveInPredicate[T ~string](raw string, value T) bool {
	return raw == string(value)
}

func SkipConstructionInPredicate[T ~string](raw string, value T) bool {
	return false && T(raw) == value
}
