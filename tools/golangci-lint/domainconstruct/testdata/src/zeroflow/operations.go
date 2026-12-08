package zeroflow

import (
	"errors"
	"reflect"
)

func EmptyStringSuffix(value ID) ID {
	return value[len(value):] // want "return produces an empty zeroflow.ID"
}

func FullStringSuffix(value ID) ID { return value[0:] }

func DynamicStringPrefix(value ID, end int) ID {
	return value[:end] // want "return may produce an empty zeroflow.ID"
}

func DynamicStringSuffix(value ID, start int) ID {
	return value[start:] // want "return may produce an empty zeroflow.ID"
}

func GuardedStringPrefix(value ID, end int) ID {
	if end <= 0 {
		return value
	}
	return value[:end]
}

func GuardedStringSubslice(value ID, start, end int) ID {
	if start == end {
		return value
	}
	return value[start:end]
}

func FixedStringPrefix(value ID) ID { return value[:1] }
func FullStringPrefix(value ID) ID  { return value[:len(value)] }

func ZeroStringPrefix(value ID, end int) ID {
	if end == 0 {
		return value[:end] // want "return produces an empty zeroflow.ID"
	}
	return value
}

func ZeroLookupKey(values map[ID]int) int {
	var id ID
	return values[id] // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]ID\""
}

func ZeroComparison(valid ID) bool {
	var id ID
	return id == valid // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]ID\""
}

func PointerPresence() bool {
	id := new(ID)
	return id != nil
}

func ZeroMethodValue() string {
	var ref Ref
	get := ref.Key
	return get() // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]Ref\""
}

func EscapingZeroMethod() func() string {
	var ref Ref
	return ref.Key // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]Ref\""
}

func ValidMethodValue(ref Ref) string {
	get := ref.Key
	return get()
}

func SelectReceive(ch <-chan ID) {
	select {
	case id := <-ch:
		Accept(id) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument;.*type: \"zeroflow[.]ID\""
	default:
	}
}

func CheckedSelectReceive(first, second <-chan ID) {
	select {
	case id, ok := <-first:
		if ok {
			Accept(id)
		}
	case id, ok := <-second:
		if !ok {
			return
		}
		Accept(id)
	default:
	}
}

func FailedSelectReceive(ch <-chan ID) {
	select {
	case id, ok := <-ch:
		if !ok {
			Accept(id) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument;.*type: \"zeroflow[.]ID\""
		}
	default:
	}
}

func SelectSend(ch chan<- ID) {
	var id ID
	select {
	case ch <- id: // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: send;.*type: \"zeroflow[.]ID\""
	default:
	}
}

func TypeMetadata() reflect.Type { return reflect.TypeOf(Ref{}) }

func BoxedFailure() (any, error) {
	var ref Ref
	return ref, errors.New("failure")
}

func StoredBoxedFailure() (any, error) {
	var ref Ref
	var payload any = ref
	return payload, errors.New("failure")
}

func EmptySliceBoxedFailure() (any, error) {
	return any([]ID{}), errors.New("failure")
}

func NilSliceBoxedFailure() (any, error) {
	return []ID(nil), errors.New("failure")
}

func PopulatedSliceBoxedFailure() (any, error) {
	return []ID{""}, errors.New("failure")
}

func UnknownSliceBoxedFailure(values []ID) (any, error) {
	return values, errors.New("failure")
}

func UncheckedBoxedSliceResults(values []ID) {
	empty, _ := EmptySliceBoxedFailure()
	AcceptAny(empty)
	absent, _ := NilSliceBoxedFailure()
	AcceptAny(absent)
	populated, _ := PopulatedSliceBoxedFailure()
	AcceptAny(populated) // want "argument may be an empty zeroflow.ID"
	unchecked, _ := UnknownSliceBoxedFailure(values)
	AcceptAny(unchecked) // want "argument may be an empty zeroflow.ID"
}

func BoxedSuccess() any {
	var ref Ref
	return ref // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]Ref\""
}

func BoxedArgument() {
	var ref Ref
	var payload any = ref
	AcceptAny(payload) // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]Ref\""
}

func BoxedTemporary(valid ID) {
	var id ID
	var payload any = id
	payload = valid
	AcceptAny(payload)
}

func BoxedAssertion() {
	var id ID
	var payload any = id
	Accept(payload.(ID)) // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]ID\""
}

func FailedAssertionDiscardsBoxedValue() *ID {
	var boxed any = ID("")
	value, _ := boxed.(*ID)
	return value
}

func PointerFailure() (*ID, error) { return new(ID), errors.New("failure") }

func UncheckedPointerResult() {
	id, _ := PointerFailure()
	AcceptPointer(id) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument;.*type: \"zeroflow[.]ID\""
}

func CheckedPointerResult() error {
	id, err := PointerFailure()
	if err != nil {
		return err
	}
	AcceptPointer(id)
	return nil
}

func ForwardPointerResult() (*ID, error) { return PointerFailure() }

func UncheckedBoxedResult() {
	payload, _ := BoxedFailure()
	AcceptAny(payload) // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]Ref\""
}

func UncheckedStoredBoxedResult() {
	payload, _ := StoredBoxedFailure()
	AcceptAny(payload) // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]Ref\""
}

func CheckedBoxedResult() error {
	payload, err := StoredBoxedFailure()
	if err != nil {
		return err
	}
	AcceptAny(payload)
	return nil
}

func OptionalPointerLookup(values map[string]*ID) { AcceptPointer(values["missing"]) }

func OptionalPointerReceive(values <-chan *ID) { AcceptPointer(<-values) }

// StagedName can be inspected during its own construction.
//
//domain:constructors NewStagedName
type StagedName string

func NewStagedName(raw string) (StagedName, error) {
	name := StagedName(raw)
	if name == "" {
		return "", ErrMissing
	}
	return name, nil
}

// BrokenName still cannot escape successfully with an invalid zero.
//
//domain:constructors NewBrokenName
type BrokenName string

func NewBrokenName() (BrokenName, error) {
	return "", nil // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]BrokenName\""
}
