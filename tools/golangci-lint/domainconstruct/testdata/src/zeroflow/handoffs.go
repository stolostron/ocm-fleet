package zeroflow

import (
	"errors"
	"iter"
	"sync"
	"sync/atomic"

	"flowhelpers"
)

func WriteSummaryAfterChannelHandoff() ID {
	var raw string
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		<-start
		raw = ""
		close(done)
	}()
	flowhelpers.AssignBeforeHandoff(&raw, start, done)
	return ID(raw) // want "return may produce an empty zeroflow.ID"
}

func WriteSummaryAfterChannelRange() ID {
	var raw string
	events := make(chan struct{})
	go func() {
		events <- struct{}{}
		raw = ""
		close(events)
	}()
	flowhelpers.AssignBeforeChannelRange(&raw, events)
	return ID(raw) // want "return may produce an empty zeroflow.ID"
}

func WriteSummaryWithoutHandoff() ID {
	var raw string
	flowhelpers.AssignNonempty(&raw)
	return ID(raw)
}

var iteratorTarget *string

func WriteSummaryBeforeIterator() ID {
	var raw string
	iteratorTarget = &raw
	assignBeforeIterator(&raw, clearIteratorTarget)
	return ID(raw) // want "return may produce an empty zeroflow.ID"
}

func assignBeforeIterator(target *string, seq iter.Seq[int]) {
	*target = "ready"
	for range seq {
	}
}

func clearIteratorTarget(func(int) bool) { *iteratorTarget = "" }

func WriteSummaryBeforeSliceRange() ID {
	var raw string
	assignBeforeSliceRange(&raw, []int{1})
	return ID(raw)
}

func assignBeforeSliceRange(target *string, values []int) {
	*target = "ready"
	for range values {
	}
}

func ReadPublishedAfterSignal(raw string, done <-chan struct{}, valid ID) ID {
	iteratorTarget = &raw
	if raw == "" {
		return valid
	}
	<-done
	return ID(raw)
}

func ReadAssignedBorrowedAfterSignal(out *ID, valid ID, done <-chan bool) ID {
	*out = valid
	<-done
	return *out
}

func ReadAssignedBorrowedAfterVisibleHandoff(out *ID, valid ID, work chan<- *ID, done <-chan bool) ID {
	*out = valid
	work <- out
	<-done
	return *out // want "(?s)certainty: possible; reason: input-may-be-zero.*operation: return"
}

func ReadAssignedBorrowedAfterDisjointHandoff(out *ID, valid ID, work chan<- *ID, done <-chan bool) ID {
	*out = valid
	other := valid
	work <- &other
	<-done
	return *out
}

func ReadAssignedAfterPrivateQueueAndSignal(valid ID, done <-chan bool) ID {
	values := [1]ID{valid}
	queue := make(chan *ID, 1)
	queue <- &values[0]
	_ = <-queue
	values[0] = valid
	<-done
	return values[0]
}

func ReadSharedAfterOnce(valid ID) ID {
	raw := "ready"
	var ready atomic.Bool
	var once sync.Once
	go func() {
		for !ready.Load() {
		}
		once.Do(func() { raw = "" })
	}()
	if raw == "" {
		return valid
	}
	ready.Store(true)
	once.Do(func() {})
	return ID(raw) // want "return may produce an empty zeroflow.ID"
}

func ReadPrivateAfterOnce(raw string, once *sync.Once, valid ID) ID {
	if raw == "" {
		return valid
	}
	once.Do(func() {})
	return ID(raw)
}

func ReadSharedAfterMapLoad(raw string, valid ID) ID {
	var ready sync.Map
	go func() {
		for {
			if _, started := ready.Load("start"); started {
				break
			}
		}
		raw = ""
		ready.Store("done", true)
	}()
	if raw == "" {
		ready.Store("start", true)
		return valid
	}
	ready.Store("start", true)
	if _, complete := ready.Load("done"); complete {
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func ReadSharedAfterMapLoadOrStore(raw string, valid ID) ID {
	var ready sync.Map
	go func() {
		for {
			if _, started := ready.Load("start"); started {
				break
			}
		}
		raw = ""
		ready.Store("done", true)
	}()
	if raw == "" {
		ready.Store("start", true)
		return valid
	}
	ready.Store("start", true)
	if _, complete := ready.LoadOrStore("done", true); complete {
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func ReadPrivateAfterMapLoad(raw string, ready *sync.Map, valid ID) ID {
	if raw == "" {
		return valid
	}
	ready.Load("done")
	return ID(raw)
}

func ReturnBoxedZeroAfterHandoff(valid ID, replace bool) any {
	var payload any = ID("")
	done := make(chan struct{})
	go func() {
		if replace {
			payload = valid
		}
		close(done)
	}()
	<-done
	return payload // want "return may produce an empty zeroflow.ID"
}

func ReadSharedAfterTryLock(raw string, valid ID) ID {
	var mutex sync.Mutex
	mutex.Lock()
	go func() {
		mutex.Lock()
		raw = ""
		mutex.Unlock()
	}()
	if raw == "" {
		mutex.Unlock()
		return valid
	}
	mutex.Unlock()
	if mutex.TryLock() {
		defer mutex.Unlock()
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func ReadSharedAfterTryRLock(raw string, valid ID) ID {
	var mutex sync.RWMutex
	mutex.RLock()
	go func() {
		mutex.Lock()
		raw = ""
		mutex.Unlock()
	}()
	if raw == "" {
		mutex.RUnlock()
		return valid
	}
	mutex.RUnlock()
	if mutex.TryRLock() {
		defer mutex.RUnlock()
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func ReadPrivateAfterTryLock(raw string, mutex *sync.Mutex, valid ID) ID {
	if raw == "" {
		return valid
	}
	if mutex.TryLock() {
		defer mutex.Unlock()
		return ID(raw)
	}
	return valid
}

func GuardedReadAfterAtomicHandoff(raw string, valid ID) ID {
	var start, done atomic.Bool
	go clearAfterAtomicSignal(&raw, &start, &done)
	if raw == "" {
		start.Store(true)
		return valid
	}
	start.Store(true)
	if done.Load() {
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func GuardedReadPrivateDuringAtomicHandoff(raw string, valid ID) ID {
	var start, done atomic.Bool
	other := ""
	go clearAfterAtomicSignal(&other, &start, &done)
	if raw == "" {
		start.Store(true)
		return valid
	}
	start.Store(true)
	if done.Load() {
		return ID(raw)
	}
	return valid
}

func GuardedReadAfterLockerHandoff(raw string, valid ID, locker sync.Locker, shared chan<- *string) ID {
	locker.Lock()
	shared <- &raw
	if raw == "" {
		locker.Unlock()
		return valid
	}
	locker.Unlock()
	locker.Lock()
	defer locker.Unlock()
	return ID(raw) // want "return may produce an empty zeroflow.ID"
}

func GuardedReadAfterPoolHandoff(raw string, valid ID, pool *sync.Pool) ID {
	start, token := make(chan struct{}), new(int)
	go func() {
		<-start
		raw = ""
		pool.Put(token)
	}()
	if raw == "" {
		close(start)
		return valid
	}
	close(start)
	if pool.Get() == token {
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

var publishedAssignedID *ID

func ResetAfterPublishingAddress(valid ID) {
	id := valid
	publishedAssignedID = &id
	id = "" // want "assignment stores an empty zeroflow.ID"
}

func GuardedReadAfterAtomicFunction(raw string, valid ID) ID {
	var start, done uint32
	go func() {
		for atomic.LoadUint32(&start) == 0 {
		}
		raw = ""
		atomic.StoreUint32(&done, 1)
	}()
	if raw == "" {
		atomic.StoreUint32(&start, 1)
		return valid
	}
	atomic.StoreUint32(&start, 1)
	if atomic.SwapUint32(&done, 0) == 1 {
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func clearAfterAtomicSignal(raw *string, start, done *atomic.Bool) {
	for !start.Load() {
	}
	*raw = ""
	done.Store(true)
}

func CollectionAfterHandoff(valid ID) []ID {
	values := []ID{valid}
	requests := make(chan []ID)
	done := make(chan struct{})
	go func() {
		request := <-requests
		request[0] = ""
		close(done)
	}()
	requests <- values
	<-done
	return values // want "return may contain an empty zeroflow.ID"
}

func RepairCollectionAfterHandoff(valid ID) []ID {
	values := []ID{valid}
	requests := make(chan []ID)
	done := make(chan struct{})
	go func() {
		request := <-requests
		request[0] = ""
		close(done)
	}()
	requests <- values
	<-done
	values[0] = valid
	return values
}

func PrivateCollectionAfterHandoff(valid ID) []ID {
	values := []ID{valid}
	done := make(chan struct{})
	go close(done)
	<-done
	return values
}

func publishFillTarget(values []ID) { published = values }

func FillAfterPublishingCall(valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	publishFillTarget(values)
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

var publishedMap = make(map[int][]ID)

func FillAfterMapPublication(valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	publishedMap[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

var publishedSlices = make([][]ID, 1)

func FillAfterGlobalSliceStore(valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	publishedSlices[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

type fillState struct{ values []ID }

func FillAfterBorrowedPointerStore(slot **fillState, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	(*slot).values = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterAssertedBorrowedStore(slot any, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	*slot.(*[]ID) = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterCheckedAssertedBorrowedStore(slot any, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	destination, ok := slot.(*[]ID)
	if !ok {
		return nil
	}
	values := []ID{valid}
	*destination = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterAssertedPrivateStore(valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	var destination []ID
	slot := any(&destination)
	*slot.(*[]ID) = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterBorrowedMapPublication(shared map[int][]ID, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	shared[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

type mapFillState struct{ targets map[int][]ID }

func FillAfterBorrowedMapFieldPublication(shared mapFillState, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	shared.targets[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterPrivateMapFieldInsertion(valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	state := mapFillState{targets: make(map[int][]ID)}
	values := []ID{valid}
	state.targets[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterReboundMapFieldInsertion(shared mapFillState, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	shared.targets = make(map[int][]ID)
	values := []ID{valid}
	shared.targets[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterSelectedMapPublication(share bool, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	sink := make(map[int][]ID)
	if share {
		sink = publishedMap
	}
	sink[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterSelectedPrivateMap(second bool, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	sink := make(map[int][]ID)
	if second {
		sink = make(map[int][]ID)
	}
	sink[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterPrivateMapInsertion(valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	private := make(map[int][]ID)
	private[0] = values
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterBorrowedMapKeyPublication(shared map[*ID]bool, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	shared[&values[0]] = true
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func FillAfterPrivateMapKeyInsertion(valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := []ID{valid}
	private := make(map[*ID]bool)
	private[&values[0]] = true
	for index := range values {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func WaitedForErrorWrite() (ID, error) {
	var lock sync.Mutex
	var worker sync.WaitGroup
	statuses := make([]error, 1)
	lock.Lock()
	worker.Add(1)
	go func(out []error) {
		lock.Lock()
		out[0] = nil
		lock.Unlock()
		worker.Done()
	}(statuses)
	statuses[0] = errors.New("initial")
	lock.Unlock()
	worker.Wait()
	return "", errors.Join(statuses...) // want "return may produce an empty zeroflow.ID"
}

func WaitWithoutSharedErrors(worker *sync.WaitGroup) (ID, error) {
	statuses := []error{errors.New("private")}
	worker.Wait()
	return "", errors.Join(statuses...)
}

func ReadAfterWorkerClearsValue(use func(ID)) {
	var lock sync.Mutex
	var worker sync.WaitGroup
	raw := "ready"
	lock.Lock()
	worker.Add(1)
	go func() {
		lock.Lock()
		raw = ""
		lock.Unlock()
		worker.Done()
	}()
	ready := raw != ""
	lock.Unlock()
	worker.Wait()
	if ready {
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
		raw = "repaired"
		use(ID(raw))
	}
}

func ReadPrivateFieldAfterWait(raw string, worker *sync.WaitGroup, use func(ID)) {
	value := struct{ raw string }{raw: raw}
	if value.raw != "" {
		worker.Wait()
		use(ID(value.raw))
	}
}

func ReadAfterWaitGroupGoClearsValue(use func(ID)) {
	var lock sync.Mutex
	var worker sync.WaitGroup
	raw := "ready"
	lock.Lock()
	worker.Go(func() {
		lock.Lock()
		raw = ""
		lock.Unlock()
	})
	ready := raw != ""
	lock.Unlock()
	worker.Wait()
	if ready {
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func IteratorWritesThroughCapturedAlias(values iter.Seq[ID], valid ID) ID {
	var id ID
	alias := &id
	found := false
	for value := range values {
		id = value
		found = true
		*alias = ""
		break
	}
	if found {
		return id // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func IteratorWritesThroughDisjointCapture(values iter.Seq[ID], valid ID) ID {
	var id, other ID
	alias := &other
	found := false
	for value := range values {
		id = value
		found = true
		*alias = ""
		break
	}
	if found {
		return id
	}
	return valid
}

func IteratorWritesFlagThroughCapturedAlias(values iter.Seq[ID], valid ID, initialize bool) ID {
	var id ID
	found := false
	alias := &found
	for value := range values {
		if initialize {
			id = value
			found = true
		}
		*alias = true
		break
	}
	if found {
		return id // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func IteratorAfterFlagHandoff(values iter.Seq[ID], work chan<- *bool, ack <-chan struct{}, use func(ID)) {
	var id ID
	found := false
	work <- &found
	<-ack
	for value := range values {
		id, found = value, true
	}
	if found {
		use(id) // want "argument may be an empty zeroflow.ID"
	}
}

func IteratorAfterHandoffReset(values iter.Seq[ID], work chan<- *bool, ack <-chan struct{}, use func(ID)) {
	var id ID
	found := false
	work <- &found
	<-ack
	found = false
	for value := range values {
		id, found = value, true
	}
	if found {
		use(id)
	}
}

func IteratorWithPrivateFlagAfterSynchronization(values iter.Seq[ID], ready <-chan struct{}, use func(ID)) {
	var id ID
	found := false
	<-ready
	for value := range values {
		id, found = value, true
	}
	if found {
		use(id)
	}
}
