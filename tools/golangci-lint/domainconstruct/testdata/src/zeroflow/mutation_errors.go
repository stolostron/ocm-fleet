package zeroflow

import "errors"

type joinState struct {
	errs  [1]error
	count int
}

func JoinAfterDisjointFieldStore() (ID, error) {
	var state joinState
	state.errs[0] = errors.New("failure")
	state.count++
	return "", errors.Join(state.errs[:]...)
}

func JoinAfterWholeValueStore(state joinState) (ID, error) {
	state.errs[0] = errors.New("failure")
	state = joinState{}
	return "", errors.Join(state.errs[:]...) // want "return may produce an empty zeroflow.ID"
}

func makePossiblyEmpty[T any](empty bool) []T {
	if empty {
		return make([]T, 0, 1)
	}
	return make([]T, 1, 1)
}

func JoinWithPossiblyAbsentWitness(empty bool) (ID, error) {
	errs := makePossiblyEmpty[error](empty)
	errs[:1][0] = errors.New("failure")
	return "", errors.Join(errs...) // want "return may produce an empty zeroflow.ID"
}

func JoinWithGuaranteedWitness(empty bool) (ID, error) {
	errs := makePossiblyEmpty[error](empty)
	all := errs[:1]
	all[0] = errors.New("failure")
	return "", errors.Join(all...)
}

func JoinAfterDirectStore(length int) (ID, error) {
	errs := make([]error, length)
	errs[0] = errors.New("failure")
	return "", errors.Join(errs...)
}

func JoinAfterStoreInLongerView(length int) (ID, error) {
	errs := make([]error, length, 1)
	errs[:1][0] = errors.New("failure")
	return "", errors.Join(errs...) // want "return may produce an empty zeroflow.ID"
}

func JoinWithPossiblyClearedWitness(empty bool) (ID, error) {
	errs := makePossiblyEmpty[error](empty)
	all := errs[:1]
	all[0] = errors.New("failure")
	clear(errs)
	return "", errors.Join(all...) // want "return may produce an empty zeroflow.ID"
}

func JoinedErrorUnaffectedByOtherRange(mutate func([]error)) (ID, error) {
	errs := []error{nil, errors.New("failure")}
	mutate(errs[:1:1])
	return "", errors.Join(errs[1:]...)
}

func JoinedErrorMayChangeThroughCapacity(mutate func([]error)) (ID, error) {
	errs := []error{nil, errors.New("failure")}
	mutate(errs[:1])
	return "", errors.Join(errs[1:]...) // want "return may produce an empty zeroflow.ID"
}

func inspectErrors(errs []error) int { return len(errs) }

func JoinedErrorAfterReadOnlyHelper() (ID, error) {
	errs := []error{errors.New("failure")}
	_ = inspectErrors(errs)
	return "", errors.Join(errs...)
}

func JoinedErrorAfterPointerMutation(invoke func(...any)) (ID, error) {
	errs := []error{errors.New("failure")}
	invoke(&errs[0])
	return "", errors.Join(errs...) // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]ID\""
}

func JoinedErrorAfterCapturedMutation(invoke func(func())) (ID, error) {
	errs := []error{errors.New("failure")}
	invoke(func() { errs[0] = nil })
	return "", errors.Join(errs...) // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]ID\""
}

func JoinedErrorAfterMutation(mutate func([]error)) (ID, error) {
	errs := []error{errors.New("failure")}
	mutate(errs)
	return "", errors.Join(errs...) // want "(?s)rule: domainzero[.]invalid-zero.*type: \"zeroflow[.]ID\""
}

type errorBox struct{ entries map[int][]error }

func clearBoxedErrors(box *errorBox) { clear(box.entries[0]) }

func JoinedErrorAfterMutationThroughMapField() (ID, error) {
	errs := make([]error, 1)
	box := &errorBox{entries: map[int][]error{0: errs}}
	errs[0] = errors.New("failure")
	clearBoxedErrors(box)
	return "", errors.Join(errs...) // want "return may produce an empty zeroflow.ID"
}

func JoinedErrorAfterDisjointMapFieldMutation() (ID, error) {
	errs := make([]error, 1)
	other := []error{errors.New("other")}
	box := &errorBox{entries: map[int][]error{0: other}}
	errs[0] = errors.New("failure")
	clearBoxedErrors(box)
	return "", errors.Join(errs...)
}

func clearQueuedError(queue <-chan *error) { *<-queue = nil }

func JoinedErrorAfterMutationThroughQueuedReference() (ID, error) {
	errs := make([]error, 1)
	queue := make(chan *error, 1)
	queue <- &errs[0]
	errs[0] = errors.New("failure")
	clearQueuedError(queue)
	return "", errors.Join(errs...) // want "return may produce an empty zeroflow.ID"
}

func JoinedErrorAfterDisjointQueuedReference() (ID, error) {
	errs := make([]error, 1)
	var other error
	queue := make(chan *error, 1)
	queue <- &other
	errs[0] = errors.New("failure")
	clearQueuedError(queue)
	return "", errors.Join(errs...)
}

type errorQueue struct{ pending <-chan *error }

func clearQueuedErrorInField(queue *errorQueue) { *<-queue.pending = nil }

func JoinedErrorAfterQueuedReferenceInField() (ID, error) {
	errs := make([]error, 1)
	queue := make(chan *error, 1)
	queue <- &errs[0]
	receiver := &errorQueue{pending: queue}
	errs[0] = errors.New("failure")
	clearQueuedErrorInField(receiver)
	return "", errors.Join(errs...) // want "return may produce an empty zeroflow.ID"
}

func JoinedErrorAfterDisjointQueuedReferenceInField() (ID, error) {
	errs := make([]error, 1)
	var other error
	queue := make(chan *error, 1)
	queue <- &other
	receiver := &errorQueue{pending: queue}
	errs[0] = errors.New("failure")
	clearQueuedErrorInField(receiver)
	return "", errors.Join(errs...)
}

func clearReferencedError(refs []*error) { *refs[0] = nil }

func JoinedErrorAfterMutationThroughAppendedPointer() (ID, error) {
	errs := make([]error, 1)
	other := errors.New("other")
	refs := make([]*error, 1, 2)
	refs[0] = &other
	_ = append(refs, &errs[0])
	errs[0] = errors.New("failure")
	clearReferencedError(refs[1:2])
	return "", errors.Join(errs...) // want "return may produce an empty zeroflow.ID"
}

func JoinedErrorAfterMutationOfDisjointAppendRange() (ID, error) {
	errs := make([]error, 1)
	other := errors.New("other")
	refs := make([]*error, 1, 2)
	refs[0] = &other
	_ = append(refs, &errs[0])
	errs[0] = errors.New("failure")
	clearReferencedError(refs[:1:1])
	return "", errors.Join(errs...)
}

func JoinedErrorAfterAppendAllocates() (ID, error) {
	errs := make([]error, 1)
	other := errors.New("other")
	refs := []*error{&other}
	_ = append(refs[:0:0], &errs[0])
	errs[0] = errors.New("failure")
	clearReferencedError(refs)
	return "", errors.Join(errs...)
}
