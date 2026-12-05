package contractbounds

import "errors"

func Simple() error { return errors.New("failure") }

func Nested(flag func() bool) error {
	if flag() {
	}
	if flag() {
	}
	if flag() {
	}
	if flag() {
	}
	if flag() {
	}
	{
		if flag() {
		}
		if flag() {
		}
		if flag() {
		}
		if flag() {
		}
		if flag() {
		}
		{
			if flag() {
			}
			if flag() {
			}
			if flag() {
			}
			if flag() {
			}
			if flag() {
			}
			return errors.New("failure")
		}
	}
}

func NestedGeneric[T any](flag func() bool, value T) T {
	if flag() {
	}
	if flag() {
	}
	if flag() {
	}
	if flag() {
	}
	if flag() {
	}
	{
		if flag() {
		}
		if flag() {
		}
		if flag() {
		}
		if flag() {
		}
		if flag() {
		}
		{
			if flag() {
			}
			if flag() {
			}
			if flag() {
			}
			if flag() {
			}
			if flag() {
			}
			return value
		}
	}
}

type WideError uint16
type NarrowError uint8
type SameWidthError int16

func (WideError) Error() string { return "wide" }
func (NarrowError) Error() string { return "narrow" }
func (SameWidthError) Error() string { return "same width" }

func NarrowingIntegerError(status WideError) NarrowError { return NarrowError(status) }
func IdentityWidthIntegerError(status WideError) SameWidthError { return SameWidthError(status) }
