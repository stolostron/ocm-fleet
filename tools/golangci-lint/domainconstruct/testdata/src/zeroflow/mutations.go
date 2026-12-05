package zeroflow

import "flowhelpers"

// StringScanner models an output API with variadic destinations.
type StringScanner interface{ Scan(...any) error }

func clearAssertedString(value *string) { *value = "" }

func MutationThroughAssertedPointer(raw string, valid ID) ID {
	pointer := &raw
	boxed := any(pointer)
	if *pointer != "" {
		clearAssertedString(boxed.(*string))
		return ID(*pointer) // want "empty zeroflow.ID"
	}
	return valid
}

func MutationThroughCheckedAssertion(raw string, valid ID) ID {
	pointer := &raw
	boxed := any(pointer)
	if *pointer != "" {
		if target, ok := boxed.(*string); ok {
			clearAssertedString(target)
			return ID(*pointer) // want "empty zeroflow.ID"
		}
	}
	return valid
}

func AssertedMutationOfUnrelatedPointer(raw string, valid ID) ID {
	pointer := &raw
	var other string
	boxed := any(&other)
	if *pointer != "" {
		clearAssertedString(boxed.(*string))
		return ID(*pointer)
	}
	return valid
}

func MutationThroughMapLookup(raw string, valid ID) ID {
	targets := map[int]*string{0: &raw}
	target := targets[0]
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

type pointerMap map[int]*string

func MutationThroughConvertedMapLookup(raw string, valid ID) ID {
	targets := map[int]*string{0: &raw}
	if raw != "" {
		flowhelpers.AssignEmpty(pointerMap(targets)[0])
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MutationThroughConvertedMapWrite(raw string, valid ID) ID {
	targets := make(map[int]*string)
	pointerMap(targets)[0] = &raw
	if raw != "" {
		flowhelpers.AssignEmpty(targets[0])
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func ConvertedMapLookupOfDisjointKey(raw, other string, valid ID) ID {
	targets := map[int]*string{0: &other, 1: &raw}
	if raw != "" {
		flowhelpers.AssignEmpty(pointerMap(targets)[0])
		return ID(raw)
	}
	return valid
}

func MutationThroughCheckedMapLookup(raw, other string, choose bool, valid ID) ID {
	targets := make(map[int]*string)
	if choose {
		targets[0] = &raw
	} else {
		targets[0] = &other
	}
	if target, ok := targets[0]; ok && raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MapLookupOfDisjointKey(raw, other string, valid ID) ID {
	targets := map[int]*string{0: &other, 1: &raw}
	target := targets[0]
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw)
	}
	return valid
}

func MapUpdateAfterLookup(raw, other string, valid ID) ID {
	targets := map[int]*string{0: &other}
	target := targets[0]
	targets[0] = &raw
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw)
	}
	return valid
}

func MutationThroughChannelReceive(raw string, valid ID) ID {
	values := make(chan *string, 1)
	values <- &raw
	target := <-values
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MutationThroughDirectionalChannel(raw string, valid ID) ID {
	values := make(chan *string, 1)
	var send chan<- *string = values
	send <- &raw
	var receive <-chan *string = values
	target := <-receive
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MutationThroughDisjointDirectionalChannel(raw *string, other string, valid ID) ID {
	values := make(chan *string, 1)
	var send chan<- *string = values
	send <- &other
	var receive <-chan *string = values
	target := <-receive
	if *raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(*raw)
	}
	return valid
}

func MutationThroughCheckedChannelReceive(raw string, valid ID) ID {
	values := make(chan *string, 1)
	values <- &raw
	if target, ok := <-values; ok && raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MutationThroughSelectReceive(raw string, valid ID) ID {
	values := make(chan *string, 1)
	values <- &raw
	select {
	case target := <-values:
		if raw != "" {
			flowhelpers.AssignEmpty(target)
			return ID(raw) // want "return may produce an empty zeroflow.ID"
		}
	default:
	}
	return valid
}

func MutationThroughMixedSelect(raw, other string, valid ID, send chan<- *string) ID {
	disjoint := make(chan *string, 1)
	disjoint <- &other
	values := make(chan *string, 1)
	values <- &raw
	select {
	case target := <-disjoint:
		if raw != "" {
			flowhelpers.AssignEmpty(target)
			return ID(raw)
		}
	case send <- &other:
	case target, ok := <-values:
		if ok && raw != "" {
			flowhelpers.AssignEmpty(target)
			return ID(raw) // want "return may produce an empty zeroflow.ID"
		}
	}
	return valid
}

func MutationThroughDisjointChannelReceive(raw *string, other string, valid ID) ID {
	values := make(chan *string, 1)
	values <- &other
	target := <-values
	if *raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(*raw)
	}
	return valid
}

func MutationThroughTwoChannelsWithSamePointer(raw string, valid ID) ID {
	first, second := make(chan *string, 1), make(chan *string, 1)
	first <- &raw
	second <- &raw
	var target *string
	select {
	case target = <-first:
	case target = <-second:
	}
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MutationThroughSharedQueue(raw, other string, valid ID) ID {
	queue := make(chan *string, 2)
	queue <- &other
	queue <- &raw
	var receive <-chan *string = queue
	target := <-receive
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MutationOfEarlierReceive(raw, other string, valid ID) ID {
	queue := make(chan *string, 2)
	queue <- &other
	target := <-queue
	queue <- &raw
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw)
	}
	return valid
}

func DynamicViewReachesSharedPointee(raw string, offset int, valid ID, mutate func([]*string)) ID {
	pointers := []*string{&raw, &raw}
	if raw != "" {
		mutate(pointers[offset:offset])
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func DynamicViewHasDisjointPointees(raw, other string, offset int, valid ID, mutate func([]*string)) ID {
	pointers := []*string{&other, &other}
	if raw != "" {
		mutate(pointers[offset:offset])
		return ID(raw)
	}
	return valid
}

func DynamicViewRespectsVisibleOverwrite(raw, other string, offset int, valid ID, mutate func([]*string)) ID {
	pointers := []*string{&raw, &other}
	pointers[0] = &other
	if raw != "" {
		mutate(pointers[offset:offset])
		return ID(raw)
	}
	return valid
}

func SendAfterChannelReceive(raw, other string, valid ID) ID {
	values := make(chan *string, 1)
	values <- &other
	target := <-values
	values <- &raw
	if raw != "" {
		flowhelpers.AssignEmpty(target)
		return ID(raw)
	}
	return valid
}

func MutationThroughBranchSelectedSlot(raw, other string, choose bool, valid ID) ID {
	slot := &other
	if choose {
		slot = &raw
	}
	if raw != "" {
		clearStringSlot(&slot)
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MutationThroughDisjointBranchSlots(raw *string, first, second string, choose bool, valid ID) ID {
	slot := &first
	if choose {
		slot = &second
	}
	if *raw != "" {
		clearStringSlot(&slot)
		return ID(*raw)
	}
	return valid
}

func MutationThroughPartiallyKnownSlot(raw *string, choose bool, rebind func(**string, *string), valid ID) ID {
	var other string
	slot := &other
	if choose {
		rebind(&slot, raw)
	}
	if *raw != "" {
		clearStringSlot(&slot)
		return ID(*raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func clearStringSlot(slot **string) { **slot = "" }

func StoreThroughMergedBorrowedPointers(first, second *ID, choose bool) {
	destination := first
	if choose {
		destination = second
	}
	*destination = "" // want "assignment stores an empty zeroflow.ID"
}

func StoreThroughLoadedParameterPointer(pp **ID) {
	**pp = "" // want "assignment stores an empty zeroflow.ID"
}

func StoreThroughAssertedPointer(destination any) {
	*destination.(*ID) = "" // want "assignment stores an empty zeroflow.ID"
}

func StoreThroughCheckedAssertedPointer(destination any) {
	if id, ok := destination.(*ID); ok {
		*id = "" // want "assignment stores an empty zeroflow.ID"
	}
}

func InitializeThroughBoxedPrivatePointer(valid ID) ID {
	id := new(ID)
	var boxed any = id
	*boxed.(*ID) = ""
	*boxed.(*ID) = valid
	return *id
}

func ReadThroughMergedPointer(valid ID, choose bool) ID {
	target := new(ID)
	if choose {
		target = &valid
	}
	return *target // want "return may produce an empty zeroflow.ID"
}

func ReadThroughNestedMergedPointer(first, second ID, useZero, useSecond bool) ID {
	target := &first
	if useZero {
		target = new(ID)
	}
	if useSecond {
		target = &second
	}
	return *target // want "return may produce an empty zeroflow.ID"
}

func ReadThroughMergedPointerAfterCall(valid ID, choose bool) ID {
	target := new(ID)
	if choose {
		target = &valid
	}
	keepIDPointer(target) // want "argument may be an empty zeroflow.ID"
	return *target       // want "return may produce an empty zeroflow.ID"
}

func keepIDPointer(*ID) {}

func ReadThroughMergedValidPointers(first, second ID, choose bool) ID {
	target := &first
	if choose {
		target = &second
	}
	keepIDPointer(target)
	return *target
}

func ReadAfterRepairThroughMergedPointer(valid ID, choose bool) ID {
	target := new(ID)
	if choose {
		target = &valid
	}
	*target = valid
	return *target
}

func StoreThroughMergedPrivatePointers(choose bool) {
	var first, second ID
	destination := &first
	if choose {
		destination = &second
	}
	*destination = ""
}

func MutationIntoRaw(scan func(*string)) {
	var raw string
	scan(&raw)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\""
}

func MutationThroughAlias(scan func(*string)) {
	var raw string
	alias := &raw
	scan(alias)
	AcceptRequest(Request{ID: ID(raw)}) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\"; path: \"ID\""
}

func MutationThroughVariadic(scanner StringScanner) error {
	var raw string
	if err := scanner.Scan(&raw); err != nil {
		return err
	}
	request := Request{ID: ID(raw)}
	AcceptRequest(request) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\"; path: \"ID\""
	return nil
}

func MutationThroughAppendedDestinations(scanner StringScanner) error {
	var raw, other string
	args := []any{&other}
	args = append(args, &raw)
	if err := scanner.Scan(args...); err != nil {
		return err
	}
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\""
	return nil
}

func MutationThroughField(invoke func(any)) {
	var raw string
	input := struct{ Destination *string }{Destination: &raw}
	invoke(input)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\""
}

func KnownZeroAfterUnrelatedMutation(invoke func(*string)) {
	var raw, other string
	invoke(&other)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func CopyBeforeRawMutation(invoke func(*string)) {
	var raw string
	copy := raw
	invoke(&raw)
	Accept(ID(copy)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func ResetAfterRawMutation(invoke func(*string)) {
	var raw string
	invoke(&raw)
	raw = ""
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func CheckedAfterRawMutation(invoke func(*string)) error {
	var raw string
	invoke(&raw)
	id, err := NewID(raw)
	if err != nil {
		return err
	}
	Accept(id)
	return nil
}

func inspectRaw(raw *string) bool { return *raw == "" }

func assignEmpty(raw *string) { *raw = "" }

func assignNonempty(raw *string) { *raw = "nonempty" }

func assignNonemptyWithLabel(raw *string, _ int) { *raw = "nonempty" }

func ReadInitializedBorrowedSlotWithLabel(raw *string, label int) ID {
	assignNonemptyWithLabel(raw, label)
	return ID(*raw)
}

func MutationThroughPointerLoadedFromSlice(raw string, valid ID) ID {
	references := []*string{&raw}
	if raw != "" {
		assignEmpty(references[0])
		return ID(raw) // want "return may produce an empty zeroflow.ID"
	}
	return valid
}

func MutationThroughDisjointPointerLoadedFromSlice(raw string, valid ID) ID {
	var other string
	references := []*string{&raw, &other}
	if raw != "" {
		assignEmpty(references[1])
		return ID(raw)
	}
	return valid
}

var sharedText struct{ value string }

func writeThenClearGlobalField(raw *string) {
	*raw = "nonempty"
	sharedText.value = ""
}

func ReadAfterPossibleGlobalFieldClear(raw *string) ID {
	writeThenClearGlobalField(raw)
	return ID(*raw) // want "return may produce an empty zeroflow.ID"
}

func ReadOnlyHelperPreservesZero() {
	var raw string
	_ = inspectRaw(&raw)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func HelperAssignsZero() {
	raw := "nonempty"
	assignEmpty(&raw)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func HelperAssignsNonzero() {
	var raw string
	assignNonempty(&raw)
	Accept(ID(raw))
}

func PrimitiveParameterMayBeZero(raw string) {
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: input-may-be-zero.*value: \"raw\".*type: \"zeroflow[.]ID\""
}

func GuardedPrimitiveParameter(raw string) {
	if raw == "" {
		return
	}
	Accept(ID(raw))
}

func TrustedDomainParameter(id ID) { Accept(id) }

func TrustedDomainFactory(produce func() ID) { Accept(produce()) }

func ValidZeroDomainConversion(total Total) NarrowID {
	return NarrowID(total) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible.*type: \"zeroflow[.]NarrowID\""
}

func ValidZeroDomainFactoryConversion(produce func() Total) NarrowID {
	return NarrowID(produce()) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible.*type: \"zeroflow[.]NarrowID\""
}

func GuardedValidZeroDomainConversion(total Total) NarrowID {
	if total == 0 {
		panic("empty ID")
	}
	return NarrowID(total)
}

func NegatedRawInput(raw int) NarrowID {
	return NarrowID(-raw) // want "return may produce a zero zeroflow.NarrowID"
}

func NegatedGuardedRawInput(raw int, fallback NarrowID) NarrowID {
	if raw == 0 {
		return fallback
	}
	return NarrowID(-raw)
}

//domain:constructors NewRuneID
type RuneID rune

func NewRuneID(raw rune) RuneID {
	if raw == 0 {
		panic("empty ID")
	}
	return RuneID(raw)
}

func RangedRuneMayBeZero(raw string, use func(RuneID)) {
	for _, value := range raw {
		use(RuneID(value)) // want "argument may be a zero zeroflow.RuneID"
	}
}

func GuardedRangedRune(raw string, use func(RuneID)) {
	for _, value := range raw {
		if value != 0 {
			use(RuneID(value))
		}
	}
}

func RangedMapKeyAndValueMayBeZero(items map[string]string) {
	for key, value := range items {
		Accept(ID(key)) // want "argument may be an empty zeroflow.ID"
		Accept(ID(value)) // want "argument may be an empty zeroflow.ID"
	}
}

func RangedMapKeyAndValueProvenNonzero(items map[string]string) {
	for key, value := range items {
		if key != "" && value != "" {
			Accept(ID(key))
			Accept(ID(value))
		}
	}
}

func ConvertDynamicallyIndexedString(index int) ID {
	values := []string{"", "ready"}
	return ID(values[index]) // want "return may produce an empty zeroflow.ID"
}

func ConvertStringAtGuardedIndex(index int, valid ID) ID {
	values := []string{"", "ready"}
	if index == 1 {
		return ID(values[index])
	}
	return valid
}

func TrustedNonzeroDomainConversion(id InspectionID) { Accept(ID(id)) }

func ConditionalZero(valid ID, condition bool) {
	var id ID
	if condition {
		id = valid
	}
	Accept(id) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible.*type: \"zeroflow[.]ID\""
}

func assignWrapped(raw *string) { (*raw) = "" }

func WrappedHelperAssignsZero() {
	raw := "nonempty"
	assignWrapped(&raw)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func conditionallyAssign(raw *string, condition bool) {
	if condition {
		*raw = "nonempty"
	}
}

func ConditionalHelperMayLeaveZero(condition bool) {
	var raw string
	conditionallyAssign(&raw, condition)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\""
}

func ImportedMutationContracts() {
	var raw string
	_ = flowhelpers.Inspect(&raw)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
	flowhelpers.AssignNonempty(&raw)
	Accept(ID(raw))
	flowhelpers.AssignEmpty(&raw)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func PrimitiveFactoryMayBeZero(produce func() string) {
	Accept(ID(produce())) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible.*type: \"zeroflow[.]ID\""
}

func PrimitiveFieldMayBeZero(input struct{ Raw string }) {
	Accept(ID(input.Raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: input-may-be-zero.*value: \"input[.]Raw\".*type: \"zeroflow[.]ID\""
}

func NestedPrimitiveFieldMayBeZero(input struct{ Metadata struct{ Name string } }) {
	Accept(ID(input.Metadata.Name)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: input-may-be-zero.*value: \"input[.]Metadata[.]Name\".*type: \"zeroflow[.]ID\""
}

type rawResourceSpec struct{ Name string }

func (s rawResourceSpec) RawReceiverFieldMayBeZero() ID {
	return ID(s.Name) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: input-may-be-zero.*value: \"s[.]Name\".*type: \"zeroflow[.]ID\""
}

func GenericPrimitiveConversion(raw string) {
	Accept(flowhelpers.Convert[ID](raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible.*type: \"zeroflow[.]ID\""
}

func GenericMutationConversion(scan func(*string)) {
	var raw string
	scan(&raw)
	Accept(flowhelpers.Convert[ID](raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\""
}

func MutatedZeroElements(mutate func([]ID)) {
	ids := make([]ID, 2)
	mutate(ids)    // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
	AcceptIDs(ids) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\""
}

func MutatedZeroElementPointer(mutate func(*ID)) {
	ids := make([]ID, 2)
	mutate(&ids[1])    // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
	AcceptIDs(ids[1:]) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-initialized-storage.*type: \"zeroflow[.]ID\""
	AcceptIDs(ids[:1]) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func MutatedOtherRange(mutate func([]ID), valid ID) {
	ids := make([]ID, 2)
	ids[0] = valid
	mutate(ids[:1:1])
	AcceptIDs(ids[1:]) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
}

func ArrayCopyBeforeMutation(mutate func([]ID)) {
	ids := [1]ID{}
	copy := ids
	mutate(ids[:])  // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
	AcceptAny(copy) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known.*type: \"zeroflow[.]ID\""
	AcceptAny(ids)  // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-value.*type: \"zeroflow[.]ID\""
}

func ConditionalArrayZero(valid ID, condition bool) {
	ids := [1]ID{}
	if condition {
		ids[0] = valid
	}
	AcceptAny(ids) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible.*type: \"zeroflow[.]ID\""
}

func UnknownMutationPreservesValidDomain(mutate func(*ID), id ID) {
	mutate(&id)
	Accept(id)
}

func UnknownMutationPreservesValidCollection(mutate func([]ID), valid ID) {
	ids := []ID{valid}
	mutate(ids)
	AcceptIDs(ids)
}

func MutationPreservesRawInputSource(mutate func(*string), raw string) {
	mutate(&raw)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: input-may-be-zero"
}

func UnknownMutationOfRawStorage(mutate func(*string)) {
	raw := "nonempty"
	mutate(&raw)
	Accept(ID(raw)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: input-may-be-zero"
}

func MutationPreservesClearedSource(mutate func([]ID), valid ID) {
	ids := []ID{valid}
	clear(ids)
	mutate(ids)    // want "(?s)rule: domainzero[.]invalid-zero; certainty: known; reason: cleared-element"
	AcceptIDs(ids) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: cleared-element"
}

func ReadClearedFieldAfterReachingCallback(edit func(*ID), valid ID) struct{ Name ID } {
	record := struct{ Name ID }{valid}
	record.Name = ""
	edit(&record.Name) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known; reason: zero-value.*operation: argument;"
	return record // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: zero-value.*operation: return;.*path: \"Name\""
}

func ReadClearedFieldAfterUnrelatedCallback(edit func(*ID), valid ID) struct{ Name ID } {
	record := struct{ Name ID }{valid}
	record.Name = ""
	other := valid
	edit(&other)
	return record // want "(?s)rule: domainzero[.]invalid-zero; certainty: known; reason: zero-value.*operation: return;.*path: \"Name\""
}

func ReadValidFieldAfterReachingCallback(edit func(*ID), valid ID) struct{ Name ID } {
	record := struct{ Name ID }{valid}
	edit(&record.Name)
	return record
}
