package flowhelpers

func Inspect(raw *string) bool { return *raw == "" }

func AssignEmpty(raw *string) { *raw = "" }

func AssignNonempty(raw *string) { *raw = "nonempty" }

func AssignBeforeHandoff(raw *string, start chan<- struct{}, done <-chan struct{}) {
	*raw = "nonempty"
	start <- struct{}{}
	<-done
}

func AssignBeforeChannelRange(raw *string, events <-chan struct{}) {
	*raw = "nonempty"
	for range events {
	}
}

func Convert[T ~string](raw string) T { return T(raw) }
