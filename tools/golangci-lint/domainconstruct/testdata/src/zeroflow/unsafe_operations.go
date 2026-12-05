package zeroflow

import (
	"errors"
	"unsafe"
)

func UnsafePointerOperand() unsafe.Pointer {
	var id ID
	return unsafe.Pointer(&id)
}

//domain:constructors NewAddress
type Address uintptr

func NewAddress() Address { return 1 }

func UnsafePointerToAddress(pointer unsafe.Pointer) Address {
	return Address(pointer)
}

func AddressThroughUnsafeHelper() Address {
	return unsafeAddress[Address](nil)
}

func UnsafeSliceOperand() []ID {
	var id ID
	return unsafe.Slice(&id, 1)
}

func UnsafeSliceDataOperand() *ID {
	return unsafe.SliceData(make([]ID, 1))
}

func UnsafeSliceWrite() (ID, error) {
	errs := []error{errors.New("failure")}
	clearErrorSlice(unsafe.Slice(&errs[0], 1))
	return "", errors.Join(errs...)
}

func UnsafeSliceDataWrite() (ID, error) {
	errs := []error{errors.New("failure")}
	clearErrorSlot(unsafe.SliceData(errs))
	return "", errors.Join(errs...)
}

func UnsafeCastDoesNotProveErrorResult() (ID, error) {
	return "", failureFromUnsafeNil() // want "return may produce an empty zeroflow.ID"
}

func TypedWriteAfterUnsafeUse() (ID, error) {
	errs := []error{errors.New("failure")}
	_ = unsafe.Pointer(&errs[0])
	clearErrorSlice(errs)
	return "", errors.Join(errs...) // want "return may produce an empty zeroflow.ID"
}

func TypedUseAfterUnsafeConversion() {
	var id ID
	_ = unsafe.Pointer(&id)
	Accept(id) // want "argument is an empty zeroflow.ID"
}

func unsafeAddress[T ~uintptr](pointer unsafe.Pointer) T {
	return T(pointer)
}

func failureFromUnsafeNil() error {
	var pointer *int
	if unsafe.Pointer(pointer) == nil {
		return errors.New("failure")
	}
	return nil
}

func clearErrorSlice(values []error) { clear(values) }

func clearErrorSlot(value *error) { *value = nil }
