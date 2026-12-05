package zeroflow

func PanicWithEmptyID() { panic(ID("")) } // want "panic uses an empty zeroflow.ID"

func PanicWithValidID(valid ID) { panic(valid) }

func PanicWithPlainPayload() { panic("stop") }

func DeferredSliceOnPanic() {
	values := make([]ID, 1)
	defer AcceptIDs(values) // want "argument contains an empty zeroflow.ID"
	panic("stop")
}

func InitializedDeferredSliceOnPanic(valid ID) {
	values := make([]ID, 1)
	defer AcceptIDs(values)
	values[0] = valid
	panic("stop")
}

func ClearedDeferredSliceOnPanic(valid ID) {
	values := []ID{valid}
	defer AcceptIDs(values) // want "argument contains an empty zeroflow.ID"
	defer clear(values)
	panic("stop")
}

func DeferredPointerAfterEvaluatingPanicOperand(valid ID) {
	value := valid
	defer AcceptPointer(&value) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: argument; value: \"value\""
	panic(clearPanicOperand((*string)(&value)))
}

func clearPanicOperand(value *string) string {
	*value = ""
	return "stop"
}
