package zeroflow

import "errors"

func clearNestedPointer(values [][]*string) {
	if pointer := values[0][0]; pointer != nil {
		*pointer = ""
	}
}

func MutateLaterNestedSlot(raw string, enabled bool) (ID, error) {
	inner := make([]*string, 1)
	outer := [][]*string{inner}
	if enabled {
		inner[0] = &raw
	}
	if raw == "" {
		return "", errors.New("empty")
	}
	clearNestedPointer(outer)
	return ID(raw), nil // want "return may produce an empty zeroflow.ID"
}

func MutateDisjointNestedSlot(raw string, enabled bool) (ID, error) {
	inner := make([]*string, 1)
	outer := [][]*string{inner}
	other := raw
	if enabled {
		inner[0] = &other
	}
	if raw == "" {
		return "", errors.New("empty")
	}
	clearNestedPointer(outer)
	return ID(raw), nil
}

type resettable string

func (value *resettable) Reset() { *value = "" }

//domain:constructors NewMarked
type Marked struct {
	resettable
	mark int
}

func NewMarked(value resettable) Marked { return Marked{resettable: value, mark: 1} }

func PromotedResetOnlyWritesReceiver(valid resettable) Marked {
	out := NewMarked(valid)
	(*Marked).Reset(&out)
	return out
}

func ExactResetWritesZero(valid resettable) ID {
	(*resettable).Reset(&valid)
	return ID(valid) // want "return produces an empty zeroflow.ID"
}

func OverwrittenField() Ref {
	var ref Ref
	ref.key = "initialized"
	ref.key = ""
	return ref // want "return .*zero zeroflow.Ref"
}

func OverwriteAfterWholeStore(valid Ref) Ref {
	var ref Ref
	ref = valid
	ref.key = ""
	return ref // want "return .*zero zeroflow.Ref"
}

func FieldReinitialized() Ref {
	var ref Ref
	ref.key = ""
	ref.key = "initialized"
	return ref
}

func ClearFieldAfterOpaqueFactory(factory func() *Ref) *Ref {
	ref := factory()
	ref.key = ""
	return ref // want "return may produce a zero zeroflow.Ref"
}

func KeepFieldsFromOpaqueFactory(factory func() *Ref) *Ref {
	return factory()
}

func ReadPointerLoadedFromField(valid ID) ID {
	box := &struct{ Value *ID }{Value: new(ID)}
	pointer := box.Value
	box.Value = &valid
	return *pointer // want "return produces an empty zeroflow.ID"
}

func ReadInitializedPointerFromField(valid ID) ID {
	box := &struct{ Value *ID }{Value: new(ID)}
	pointer := box.Value
	*pointer = valid
	return *pointer
}

type refRow struct{ Ref Ref }

func ReturnFieldFromCompleteFill(ref Ref) Ref {
	rows := make([]refRow, 2)
	for i := range rows {
		rows[i].Ref = ref
	}
	return rows[0].Ref
}

func ReturnResetFieldAfterCompleteFill(ref Ref) Ref {
	rows := make([]refRow, 2)
	for i := range rows {
		rows[i].Ref = ref
	}
	rows[0].Ref.key = ""
	return rows[0].Ref // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: input-may-be-zero.*operation: return"
}

func NewCopiedRef(valid Ref) Ref {
	values := make([]refRow, 1)
	copy(values, []refRow{{Ref: valid}})
	return values[0].Ref
}

func NewClearedCopiedRef(valid Ref) Ref {
	values := make([]refRow, 1)
	copy(values, []refRow{{Ref: valid}})
	values[0].Ref.key = ""
	return values[0].Ref // want "return may produce a zero zeroflow.Ref"
}

func NewRepairedCopiedRef(valid Ref) Ref {
	values := make([]refRow, 1)
	copy(values, []refRow{{Ref: valid}})
	values[0].Ref.key = ""
	values[0].Ref.key = "repaired"
	return values[0].Ref
}

func SiblingFieldKeepsNonzero() Marked {
	var value Marked
	value.mark = 1
	value.resettable = "initialized"
	value.resettable = ""
	return value
}

//domain:constructors NewBulkClearedRecord NewPartiallyClearedRecord NewRepairedBulkClearedRecord NewCopiedZeroRecord NewCopyWithWitness NewCopyWithNonzeroSource NewRepairedCopiedRecord NewAppendedZeroRecord NewAppendWithAllocation NewRepairedAppendedRecord
type BulkRecord struct{ names [2]string }

func NewBulkClearedRecord() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	clear(value.names[:])
	return value // want "return produces a zero zeroflow.BulkRecord"
}

func NewPartiallyClearedRecord() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	clear(value.names[1:])
	return value
}

func NewRepairedBulkClearedRecord() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	clear(value.names[:])
	value.names[1] = "repaired"
	return value
}

func NewCopiedZeroRecord() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	copy(value.names[:1], []string{"", "replacement"})
	return value // want "return produces a zero zeroflow.BulkRecord"
}

func NewAppendedZeroRecord() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	_ = append(value.names[:0], "")
	return value // want "return produces a zero zeroflow.BulkRecord"
}

func NewAppendWithAllocation() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	_ = append(value.names[:0:0], "")
	return value
}

func NewRepairedAppendedRecord() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	_ = append(value.names[:0], "")
	value.names[0] = "repaired"
	return value
}

func NewCopyWithWitness() BulkRecord {
	var value BulkRecord
	value.names[1] = "ready"
	copy(value.names[:], []string{""})
	return value
}

func NewCopyWithNonzeroSource() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	copy(value.names[:], []string{"replacement"})
	return value
}

func NewRepairedCopiedRecord() BulkRecord {
	var value BulkRecord
	value.names[0] = "ready"
	copy(value.names[:], []string{""})
	value.names[0] = "repaired"
	return value
}

func PreviousIterationError(read func() error, stop func() bool) (ID, error) {
	previous := errors.New("initial")
	for {
		next := read()
		if next != nil && stop() {
			return "", previous // want "return may produce an empty zeroflow.ID"
		}
		previous = next
	}
}

func CurrentIterationError(read func() error, stop func() bool) (ID, error) {
	for {
		next := read()
		if next != nil && stop() {
			return "", next
		}
	}
}

func SharedFill(length int, valid ID) []ID {
	values := make([]ID, length)
	writes := make(chan int)
	ack := make(chan struct{})
	go func(target []ID) {
		for range len(target) {
			index := <-writes
			target[index] = "" // want "assignment stores an empty zeroflow.ID"
			ack <- struct{}{}
		}
	}(values) // want "argument contains an empty zeroflow.ID"
	for index := 0; index < len(values); index++ {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values // want "return may contain an empty zeroflow.ID"
}

func PrivateFill(length int, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := make([]ID, length)
	for index := 0; index < len(values); index++ {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

var published []ID

func PublishEmptyViewThenWrite() ID {
	var values [1]ID
	published = values[:0]
	writePublishedFirst()
	return values[0] // want "(?s)certainty: possible; reason: zero-initialized-storage.*operation: return"
}

var publishedViews struct {
	first, second []ID
}

func PublishFieldThenWrite() ID {
	var values [1]ID
	publishedViews.first = values[:0]
	writePublishedField()
	return values[0] // want "(?s)certainty: possible; reason: zero-initialized-storage.*operation: return"
}

func PublishDisjointFieldThenWrite() ID {
	var values [1]ID
	publishedViews.second = values[:0]
	writePublishedField()
	return values[0] // want "(?s)certainty: known; reason: zero-initialized-storage.*operation: return"
}

func PublishSelectedViewThenWrite(chooseSecond bool) ID {
	var first, second [1]ID
	view := first[:0]
	if chooseSecond {
		view = second[:0]
	}
	publishedViews.first = view
	writePublishedField()
	return first[0] // want "(?s)certainty: possible; reason: zero-initialized-storage.*operation: return"
}

func ReplacePublishedFieldBeforeWrite(valid ID, observe bool, read func()) ID {
	var values [1]ID
	publishedViews.first = values[:0]
	if observe {
		read()
	}
	publishedViews.first = []ID{valid}
	writePublishedField()
	return values[0] // want "(?s)certainty: known; reason: zero-initialized-storage.*operation: return"
}

func writePublishedField() { publishedViews.first[:1][0] = "filled" }

func PublishFullViewThenWrite() ID {
	var values [1]ID
	published = values[:] // want "assignment stores an empty zeroflow.ID at path \\[0\\]"
	writePublishedFirst()
	return values[0] // want "(?s)certainty: possible; reason: zero-initialized-storage.*operation: return"
}

func PublishEmptyViewThenCall(call func()) ID {
	var values [1]ID
	published = values[:0]
	call()
	return values[0] // want "(?s)certainty: known; reason: zero-initialized-storage.*operation: return"
}

func PublishEmptyViewThenPassView(write func([]ID)) ID {
	var values [1]ID
	view := values[:0]
	published = view
	write(view)
	return values[0] // want "(?s)certainty: possible; reason: zero-initialized-storage.*operation: return"
}

func PublishValidViewThenPassView(valid ID, write func([]ID)) ID {
	values := [1]ID{valid}
	view := values[:0]
	published = view
	write(view)
	return values[0]
}

func PublishEmptyViewThenCaptureView(write func(func())) ID {
	var values [1]ID
	view := values[:0]
	published = view
	write(func() { view[:1][0] = "filled" })
	return values[0] // want "(?s)certainty: possible; reason: zero-initialized-storage.*operation: return"
}

func PublishCappedViewThenWrite() ID {
	var values [2]ID
	published = values[1:2:2] // want "assignment stores an empty zeroflow.ID at path \\[0\\]"
	writePublishedFirst()
	return values[0] // want "(?s)certainty: known; reason: zero-initialized-storage.*operation: return"
}

func PublishViewThenWriteDisjoint() ID {
	var values [2]ID
	published = values[:0]
	writePublishedSecond()
	return values[0] // want "(?s)certainty: known; reason: zero-initialized-storage.*operation: return"
}

func PublishViewThenRead() ID {
	var values [1]ID
	published = values[:0]
	_ = lenPublished()
	return values[0] // want "(?s)certainty: known; reason: zero-initialized-storage.*operation: return"
}

func ReplacePublishedViewBeforeWrite(valid ID) ID {
	var values [1]ID
	published = values[:0]
	published = []ID{valid}
	writePublishedFirst()
	return values[0] // want "(?s)certainty: known; reason: zero-initialized-storage.*operation: return"
}

func PublishViewThenRepair(valid ID) ID {
	var values [1]ID
	published = values[:0]
	writePublishedFirst()
	values[0] = valid
	return values[0]
}

var publishedRaw []string

func PublishViewThenInitializeBySummary() ID {
	var values [1]string
	publishedRaw = values[:0]
	writeValidRaw(&values[0])
	return ID(values[0])
}

func writePublishedFirst()  { published[:1][0] = "filled" }
func writePublishedSecond() { published[:2][1] = "filled" }
func lenPublished() int     { return len(published) }

func StoreThroughMergedGlobalSlice(useLocal bool) {
	values := published
	if useLocal {
		values = make([]ID, 1)
	}
	values[0] = "" // want "assignment stores an empty zeroflow.ID"
}

func StoreThroughMergedPrivateSlice(useOther bool) {
	values := make([]ID, 1)
	if useOther {
		values = make([]ID, 2)
	}
	values[0] = ""
}

func PublishedFill(length int, valid ID, writes chan<- int, ack <-chan struct{}) []ID {
	values := make([]ID, length)
	for index := 0; index < len(values); index++ {
		values[index] = valid
	}
	published = values
	for index := 0; index < len(values); index++ {
		values[index] = valid
		writes <- index
		<-ack
	}
	return values
}

func PublishedWorker(writes <-chan int, ack chan<- struct{}) {
	for index := range writes {
		published[index] = "" // want "assignment stores an empty zeroflow.ID"
		ack <- struct{}{}
	}
}

var publishedRows []projectedRow

func WriteThroughPublishedView(index int) {
	rows := publishedRows[:1]
	rows[index].ID = "" // want "assignment stores an empty zeroflow.ID"
}

func PublishedFillWithoutHandoff(length int, valid ID) []ID {
	values := make([]ID, length)
	for index := 0; index < len(values); index++ {
		values[index] = valid
	}
	published = values
	for index := 0; index < len(values); index++ {
		values[index] = valid
	}
	return values
}

func PublishedFillWithHandoffOnEarlyExit(length int, valid ID, stop bool, ack <-chan struct{}) []ID {
	values := make([]ID, length)
	for index := 0; index < len(values); index++ {
		values[index] = valid
	}
	published = values
	for index := 0; index < len(values); index++ {
		values[index] = valid
		if stop {
			<-ack
			return nil
		}
	}
	return values
}

func SharedJoinAfterHandoff() (ID, error) {
	statuses := make([]error, 1)
	start, done := make(chan struct{}), make(chan struct{})
	go func(target []error) {
		<-start
		clear(target)
		close(done)
	}(statuses)
	statuses[0] = errors.New("failure")
	close(start)
	<-done
	return "", errors.Join(statuses...) // want "return may produce an empty zeroflow.ID"
}

func PrivateJoinAfterHandoff(start chan<- struct{}, done <-chan struct{}) (ID, error) {
	statuses := []error{errors.New("failure")}
	close(start)
	<-done
	return "", errors.Join(statuses...)
}

func SharedJoinAfterRepair() (ID, error) {
	statuses := make([]error, 1)
	done := make(chan struct{})
	go func(target []error) {
		clear(target)
		close(done)
	}(statuses)
	<-done
	statuses[0] = errors.New("failure")
	return "", errors.Join(statuses...)
}

var sharedRaw string

var sharedRawArray [1]string

func clearSharedRawArray(_ *string) { clear(sharedRawArray[:]) }

func BorrowedAfterClearPackageStorage(raw *string, valid ID) ID {
	if *raw == "" {
		return valid
	}
	clearSharedRawArray(raw)
	return ID(*raw) // want "return may produce an empty zeroflow.ID"
}

func PrivateAfterClearPackageStorage(raw string, valid ID) ID {
	if raw == "" {
		return valid
	}
	clearSharedRawArray(&raw)
	return ID(raw)
}

func clearGlobalOnly(_ *string) { sharedRaw = "" }

func BorrowedAfterGlobalWrite(target *string) (ID, error) {
	if *target == "" {
		return "", errors.New("empty")
	}
	clearGlobalOnly(target)
	return ID(*target), nil // want "return may produce an empty zeroflow.ID"
}

func PrivateAfterGlobalWrite(target string) (ID, error) {
	if target == "" {
		return "", errors.New("empty")
	}
	clearGlobalOnly(&target)
	return ID(target), nil
}

func initializeThenWriteGlobal(target *string) {
	*target = "valid"
	sharedRaw = ""
}

func BorrowedInitialization(target *string) ID {
	initializeThenWriteGlobal(target)
	return ID(*target) // want "return may produce an empty zeroflow.ID"
}

func PrivateInitialization() ID {
	var target string
	initializeThenWriteGlobal(&target)
	return ID(target)
}

func InitializeOneDynamicElement(write, read int) ID {
	rows := make([]struct{ raw string }, 2)
	writeValidRaw(&rows[write].raw)
	return ID(rows[read].raw) // want "return may produce an empty zeroflow.ID"
}

func InitializeFixedElement() ID {
	rows := make([]struct{ raw string }, 2)
	writeValidRaw(&rows[0].raw)
	return ID(rows[0].raw)
}

func clearMapValue(values map[int]*string) { *values[0] = "" }

func MapMayReachGuardedValue(raw string, use func(ID)) {
	if raw != "" {
		clearMapValue(map[int]*string{0: &raw})
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func MapWithDisjointValue(raw, other string, use func(ID)) {
	if raw != "" {
		clearMapValue(map[int]*string{0: &other})
		use(ID(raw))
	}
}

func putReference(values map[int]*string, value *string) { values[0] = value }

func clearReference(value *string) { *value = "" }

func ClosureResultMayReachGuardedValue(raw string, use func(ID)) {
	pointer := func() *string { return &raw }()
	if raw != "" {
		clearReference(pointer)
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func ClosureResultWithDisjointValue(raw, other string, use func(ID)) {
	pointer := func() *string { return &other }()
	if raw != "" {
		clearReference(pointer)
		use(ID(raw))
	}
}

func clearFirstReference(values []*string) { *values[0] = "" }

func DynamicCopyMayReachGuardedValue(raw, other string, start int, use func(ID)) {
	source := []*string{&other, &raw}
	target := make([]*string, 1)
	copy(target, source[start:])
	if raw != "" {
		clearFirstReference(target)
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func DynamicCopyHasNoWriteToGuardedValue(raw, other string, start int, use func(ID)) {
	source := []*string{&raw, &other}
	target := []*string{&other, &other}
	copy(target[1:], source[start:])
	if raw != "" {
		clearFirstReference(target[:1:1])
		use(ID(raw))
	}
}

func MapLookupAfterHelperWrite(raw string, use func(ID)) {
	values := make(map[int]*string)
	putReference(values, &raw)
	selected := values[0]
	if raw != "" {
		clearReference(selected)
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func MapLookupAfterClosureWrite(raw string, use func(ID)) {
	values := make(map[int]*string)
	fill := func(target map[int]*string) { target[0] = &raw }
	fill(values)
	selected := values[0]
	if raw != "" {
		clearReference(selected)
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func RangePointerMayReachGuardedValue(raw string, use func(ID)) {
	for _, pointer := range map[int]*string{0: &raw} {
		if raw != "" {
			clearReference(pointer)
			use(ID(raw)) // want "argument may be an empty zeroflow.ID"
		}
	}
}

func RangePointerWithDisjointValue(raw, other string, use func(ID)) {
	keepStringPointer(&raw)
	for _, pointer := range map[int]*string{0: &other} {
		if raw != "" {
			clearReference(pointer)
			use(ID(raw))
		}
	}
}

func keepStringPointer(*string) {}

func MapLookupAfterDisjointHelperWrite(raw, other string, use func(ID)) {
	values := make(map[int]*string)
	putReference(values, &other)
	_ = countReferences(values, &raw)
	selected := values[0]
	if raw != "" {
		clearReference(selected)
		use(ID(raw))
	}
}

func countReferences(values map[int]*string, _ *string) int { return len(values) }

func sendReference(values chan *string, value *string) { values <- value }

func ReceiveAfterHelperSend(raw string, use func(ID)) {
	values := make(chan *string, 1)
	sendReference(values, &raw)
	selected := <-values
	if raw != "" {
		clearReference(selected)
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func ReceiveAfterDisjointHelperSend(raw, other string, use func(ID)) {
	values := make(chan *string, 1)
	sendReference(values, &other)
	selected := <-values
	if raw != "" {
		clearReference(selected)
		use(ID(raw))
	}
}

func ReceiveAfterSelectSend(raw string, use func(ID)) {
	values := make(chan *string, 1)
	select {
	case values <- &raw:
	default:
		return
	}
	selected := <-values
	if raw != "" {
		clearReference(selected)
		use(ID(raw)) // want "argument may be an empty zeroflow.ID"
	}
}

func ReceiveAfterDisjointSelectSend(raw, other string, use func(ID)) {
	values := make(chan *string, 1)
	select {
	case values <- &other:
	default:
		return
	}
	selected := <-values
	if raw != "" {
		clearReference(selected)
		use(ID(raw))
	}
}
