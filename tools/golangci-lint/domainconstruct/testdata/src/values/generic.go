package values

//domain:constructors MakerAlias.Build
type AliasBuilt string // want AliasBuilt:"requires constructors"

type maker[T ~string] struct{}
type MakerAlias = maker[AliasBuilt]
type OtherMaker[T ~string] struct{}

func (maker[T]) Build(raw string) T { return T(raw) }

func (OtherMaker[T]) Build(raw string) T { return T(raw) }

func CallApprovedAlias(raw string) AliasBuilt { return (MakerAlias{}).Build(raw) }

func CallUnapprovedReceiver(raw string) AliasBuilt {
	return (OtherMaker[AliasBuilt]{}).Build(raw) // want "construct values.AliasBuilt through MakerAlias.Build"
}

func SendAs[T ~string](raw string, out chan<- T) { out <- T(raw) }

func RelaySendAs[T ~string](raw string, out chan<- T) { SendAs(raw, out) }

func SendTyped[T ~string](value T, out chan<- T) { out <- T(value) }

func SendZero[T ~string](out chan<- T) { out <- T("") }

func ConsumeAs[T ~string](raw string, consume func(T)) { consume(T(raw)) }

func ConsumeBuilt[T ~string](raw string, consume func(T)) { consume(RawCast[T](raw)) }

func ConsumeSliceOfConversion[T ~string](raw string, consume func([]T)) { consume([]T{T(raw)}) }

func ConsumeSliceOfLocal[T ~string](raw string, consume func([]T)) {
	value := T(raw)
	consume([]T{value})
}

func ConsumeSliceOfExisting[T any](value T, consume func([]T)) { consume([]T{value}) }

func ConsumeConstructed[T any](value T, consume func(T)) { consume(value) }

func PanicAs[T ~string](raw string) { panic(T(raw)) }

func PanicConstructed[T any](value T) { panic(value) }

func DiscardField[T ~string](raw string) int {
	return struct {
		Kept      int
		Discarded T
	}{5, T(raw)}.Kept
}

func SendAndReturn[T ~string](raw string, out chan<- T) T {
	value := T(raw)
	out <- value
	return value
}
