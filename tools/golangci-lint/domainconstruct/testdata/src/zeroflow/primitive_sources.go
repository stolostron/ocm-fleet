package zeroflow

//domain:constructors NewAssertedID
type AssertedID string

func NewAssertedID(box any) AssertedID {
	return AssertedID(box.(string)) // want "return may produce an empty zeroflow.AssertedID"
}

func CheckedRawAssertion(box any, valid ID) ID {
	if raw, ok := box.(string); ok {
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func GuardedRawAssertion(box any, valid ID) ID {
	raw := box.(string)
	if raw != "" {
		return ID(raw)
	}
	return valid
}

func DirectDomainAssertion(box any) ID { return box.(ID) }

func CheckedRawLookup(values map[string]string, use func(ID)) {
	if raw, ok := values["key"]; ok {
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
	if raw, ok := values["key"]; ok && raw != "" {
		use(ID(raw))
	}
}

func CheckedTypedLookup(values map[string]ID, use func(ID)) {
	if value, ok := values["key"]; ok {
		use(value)
	}
}

func CheckedRawReceive(values <-chan string, use func(ID)) {
	if raw, ok := <-values; ok {
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
	if raw, ok := <-values; ok && raw != "" {
		use(ID(raw))
	}
}

func CheckedRawSelect(values <-chan string, use func(ID)) {
	select {
	case raw, ok := <-values:
		if ok {
			use(ID(raw)) // want "argument may be an empty zeroflow.ID"
			if raw != "" {
				use(ID(raw))
			}
		}
	default:
	}
}

func StringSliceLengths(raw string, size int, use func(ID)) {
	use(ID(raw[:0]))        // want "argument is an empty zeroflow.ID"
	use(ID(raw[size:size])) // want "argument is an empty zeroflow.ID"
	use(ID(raw[:1]))
}

func implicitRuneZero[T ~string]() T {
	var value rune
	return T(value)
}

func implicitStringZero[T ~string]() T {
	var value string
	return T(value)
}

func ConsumeImplicitZero(use func(ID)) {
	use(implicitRuneZero[ID]())
	use(implicitStringZero[ID]()) // want "argument is an empty zeroflow.ID"
}

//domain:constructors NewIndexedByte
type IndexedByte byte

func NewIndexedByte(raw byte) IndexedByte { return IndexedByte(raw) }

func ReadZeroByte(index int) IndexedByte {
	return IndexedByte("\x00"[index]) // want "(?s)certainty: known;.*operation: return"
}

func ReadNonzeroByte(index int) IndexedByte {
	return IndexedByte("A"[index])
}
