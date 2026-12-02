package protection

import "errors"

func exactCountZero[T Count]() T { return T(0) }

func exactCountNonzero[T Count]() T {
	return T(1) // want "construct protection.Count through NewCount"
}

//domain:constructors newExactText
type exactText string // want exactText:"requires constructors"

func newExactText(raw string) exactText { return exactText(raw) }

func exactTextZero[T exactText]() T { return T("") }

func exactTextFromInteger[T exactText]() T {
	return T(0) // want "construct protection.exactText through newExactText"
}

func castPresent[T ~int](raw int) (T, bool) { return T(raw), true }

//domain:presence
func forwardPresence[T ~int](raw int) (T, bool) { return castPresent[T](raw) }

func ForwardedConstruction(raw int) {
	_, _ = forwardPresence[Count](raw) // want "construct protection.Count through NewCount"
}

func declarePresent[T ~int](raw int) T {
	var value, _ = castPresent[T](raw)
	return value
}

func assignPresent[T ~int](raw int) T {
	value, _ := castPresent[T](raw)
	return value
}

func TupleVariableConstruction(raw int) {
	_ = declarePresent[Count](raw) // want "construct protection.Count through NewCount"
	_ = assignPresent[Count](raw) // want "construct protection.Count through NewCount"
	_ = declarePresent[int](raw)
}

func castCount[T ~int](_ bool, raw int) T { return T(raw) }

func ConstructionInGenericArgument(raw int, text string, known exactText) {
	_ = castCount[Count](exactText(text) == known, raw) // want "construct protection.Count through NewCount" "construct protection.exactText through newExactText"
}

//domain:constructors newLiteralRecord
type literalRecord struct{ Value int } // want literalRecord:"requires constructors"

func newLiteralRecord(value int) literalRecord { return literalRecord{Value: value} }

func buildLiteral[T ~struct{ Value int }](value int) T { return T{Value: value} }

func boxLiteral[T ~struct{ Value int }](value int) any { return buildLiteral[T](value) }

func buildEmptyLiteral[T ~struct{ Value int }]() T { return T{} }

func buildZeroLiteral[T ~struct{ Value int }]() T { return T{Value: 0} }

func GenericLiteralConstruction(value int) {
	_ = buildLiteral[literalRecord](value) // want "construct protection.literalRecord through newLiteralRecord"
	_ = boxLiteral[literalRecord](value)   // want "construct protection.literalRecord through newLiteralRecord"
	_ = buildLiteral[struct{ Value int }](value)
	_ = buildEmptyLiteral[literalRecord]()
	_ = buildZeroLiteral[literalRecord]()
}

func convertThroughArray[T ~int](raw int) T { return [1]T{T(raw)}[0] }

func convertThroughKeyedArray[T ~int](raw int) T { return [2]T{1: T(raw)}[1] }

func copyThroughArray[T ~int](value T) T { return [1]T{value}[0] }

func FixedArrayIndexConstruction(raw int, count Count) {
	_ = convertThroughArray[Count](raw)       // want "construct protection.Count through NewCount"
	_ = convertThroughKeyedArray[Count](raw)  // want "construct protection.Count through NewCount"
	_ = copyThroughArray[Count](count)
}

func useRejected[T ~int](raw int) (T, error) {
	return T(raw), errors.New("failure")
}

func forwardRejected[T ~int](raw int) (T, error) {
	return useRejected[T](raw)
}

func zeroOnFailure[T ~int]() (T, error) { return T(0), errors.New("failure") }

func FailureDoesNotAuthorizeConstruction(raw int) {
	_, _ = useRejected[Count](raw)     // want "construct protection.Count through NewCount"
	_, _ = forwardRejected[Count](raw) // want "construct protection.Count through NewCount"
	_, _ = zeroOnFailure[Count]()
}

func rejectedRecord[T ~struct{ Value int }](raw int) (T, error) {
	return T{Value: raw}, errors.New("failure")
}

func useRejectedRecord(raw int) {
	_, _ = rejectedRecord[literalRecord](raw) // want "construct protection.literalRecord through newLiteralRecord"
	_, _ = rejectedRecord[struct{ Value int }](raw)
}

//domain:constructors newErrorCode
type errorCode int // want errorCode:"requires constructors"

func newErrorCode(code int) errorCode { return errorCode(code) }

func (code errorCode) Error() string { return "error code" }

func boxConstructedError[T interface{ ~int; Error() string }](raw int) error { return T(raw) }

func boxExistingError[T error](value T) error { return value }

func CheckBoxedErrorConstruction(raw int, code errorCode) {
	_ = boxConstructedError[errorCode](raw) // want "construct protection.errorCode through newErrorCode"
	_ = boxExistingError(code)
}

func boxConversion[T ~int](raw int) any { return any(T(raw)) }
func boxCopy[T ~int](value T) any       { return T(value) }

func forwardBoxConversion[T ~int](raw int) any {
	return boxConversion[T](raw)
}

func recastField[T ~int, U ~int](input *struct{ Inner *struct{ Value U } }) T {
	return T(input.Inner.Value)
}

func BoxedConstruction(raw int, value Count, input *struct{ Inner *struct{ Value int } }, typed *struct{ Inner *struct{ Value Count } }) {
	_ = boxConversion[Count](raw)        // want "construct protection.Count through NewCount"
	_ = forwardBoxConversion[Count](raw) // want "construct protection.Count through NewCount"
	_ = boxConversion[int](raw)
	_ = boxCopy[Count](value)
	_ = recastField[Count](input) // want "construct protection.Count through NewCount"
	_ = recastField[Count](typed)
}

func eraseConvertedType[T ~int](raw int) int { return int(T(raw)) }

func chooseField[T ~int](raw int, fromRaw bool) struct{ Field T } {
	if fromRaw {
		return struct{ Field T }{Field: T(raw)}
	}
	return struct{ Field T }{}
}

func projectChosenField[T ~int](raw int, fromRaw bool) T {
	return chooseField[T](raw, fromRaw).Field
}

func NestedConversions(raw int, fromRaw bool) {
	_ = eraseConvertedType[Count](raw) // want "construct protection.Count through NewCount"
	_ = eraseConvertedType[int](raw)
	_ = projectChosenField[Count](raw, fromRaw) // want "construct protection.Count through NewCount"
	_ = projectChosenField[int](raw, fromRaw)
}

type sourceField[T ~int] struct{ Value T }
type convertedField[T ~int] struct{ Value T }

func projectConvertedField[T ~int](raw int) T {
	return convertedField[T](sourceField[T]{Value: T(raw)}).Value
}

func projectCopiedField[T ~int](value T) T {
	return convertedField[T](sourceField[T]{Value: value}).Value
}

func UseConvertedField(raw int, value Count) {
	_ = projectConvertedField[Count](raw) // want "construct protection.Count through NewCount"
	_ = projectCopiedField(value)
}

func nilPointer[T ~*Count]() T { return T(nil) }
func castPointer[T ~*Count](value *int) T { return T(value) }

func UseConvertedPointer(value *int) {
	_ = nilPointer[*Count]()
	_ = castPointer[*Count](value) // want "construct protection.Count through NewCount"
}

func pickPointer[T ~int](raw int, convert bool) *T {
	if convert {
		return new(T(raw))
	}
	return new(T)
}

func loadPointer[T ~int](raw int, convert bool) T {
	return *pickPointer[T](raw, convert)
}

func DereferenceChoice(raw int, convert bool) Count {
	return loadPointer[Count](raw, convert) // want "construct protection.Count through NewCount"
}
