package protection

import (
	"maps"
	"slices"
)

func WriteThroughReboundDescriptor(record Record) {
	items := []int{1}
	pointer := &items
	items = record.items
	(*pointer)[0] = 2 // want "modify protection.Record through NewRecord"
}

func WriteThroughDetachedDescriptor(record Record) {
	items := record.items
	pointer := &items
	items = []int{1}
	(*pointer)[0] = 2
}

func WriteThroughSelectedDescriptor(record Record, chooseSecond bool) {
	first, second := []int{1}, []int{1}
	pointer := &first
	if chooseSecond {
		pointer = &second
	}
	second = record.items
	(*pointer)[0] = 2 // want "modify protection.Record through NewRecord"
}

func WriteThroughCopiedSelectedDescriptor(record Record, chooseSecond bool) {
	first, second := []int{1}, []int{1}
	pointer := &first
	if chooseSecond {
		pointer = &second
	}
	copyOfPointer := pointer
	first = record.items
	(*copyOfPointer)[0] = 2 // want "modify protection.Record through NewRecord"
}

func WriteThroughDetachedSelectedDescriptor(record Record, chooseSecond bool) {
	first, second := record.items, record.items
	pointer := &first
	if chooseSecond {
		pointer = &second
	}
	first, second = []int{1}, []int{1}
	(*pointer)[0] = 2
}

func RebindThroughSelectedDescriptor(record Record, chooseSecond bool) {
	first, second := []int{1}, []int{1}
	pointer := &first
	if chooseSecond {
		pointer = &second
	}
	*pointer = record.items
	(*pointer)[0] = 2 // want "modify protection.Record through NewRecord"
	second[0] = 3     // want "modify protection.Record through NewRecord"
}

func DetachThroughSelectedDescriptor(record Record, chooseSecond bool) {
	first, second := record.items, record.items
	pointer := &first
	if chooseSecond {
		pointer = &second
	}
	copyOfPointer := pointer
	*pointer = []int{1}
	(*copyOfPointer)[0] = 2
	first[0] = 3 // want "modify protection.Record through NewRecord"
}

func WriteAfterSelectedDescriptorReplacedAgain(record Record, chooseSecond bool) {
	first, second := record.items, record.items
	pointer := &first
	if chooseSecond {
		pointer = &second
	}
	*pointer = []int{1}
	second = record.items
	(*pointer)[0] = 2 // want "modify protection.Record through NewRecord"
}

func ReplaceDescriptorOrSpareField(record Record, useLocal bool) {
	items := record.items
	var spare struct{ items []int }
	pointer := &spare.items
	if useLocal {
		pointer = &items
	}
	*pointer = []int{1}
	(*pointer)[0] = 2
	items[0] = 3 // want "modify protection.Record through NewRecord"
}

func ReplaceDescriptorOrParameter(record Record, spare *[]int, useSpare bool) {
	items := record.items
	pointer := &items
	if useSpare {
		pointer = spare
	}
	*pointer = []int{1}
	items[0] = 3 // want "modify protection.Record through NewRecord"
}

func ReplaceOnlyReachableDescriptor(record Record, spare *[]int, useLocal bool) {
	items := record.items
	pointer := spare
	if useLocal {
		pointer = &items
	} else {
		return
	}
	*pointer = []int{1}
	items[0] = 3
}

func WriteThroughReboundCapture(record Record) {
	items := []int{1}
	write := func() { items[0] = 2 } // want "modify protection.Record through NewRecord"
	items = record.items
	write()
}

func WriteThroughDetachedCapture(record Record) {
	items := record.items
	write := func() { items[0] = 2 }
	items = []int{1}
	write()
}

func WriteOnFirstLoopEntry(record Record, count int) {
	items := record.items
	for index := 0; index < count; items = []int{1} {
		items[0] = 2 // want "modify protection.Record through NewRecord"
		index++
	}
}

func DetachBeforeLoopWrite(record Record, count int) {
	items := record.items
	for index := 0; index < count; items = []int{1} {
		items = []int{1}
		items[0] = 2
		index++
	}
}

func WriteAfterRangeContinue(record Record, choices []bool) {
	items := []int{1}
	for _, choose := range choices {
		if choose {
			items = record.items
			continue
		}
		items = []int{1}
	}
	items[0] = 2 // want "modify protection.Record through NewRecord"
}

func DetachAfterRangeContinue(record Record, choices []bool) {
	items := []int{1}
	for _, choose := range choices {
		if choose {
			items = record.items
			continue
		}
		items = []int{1}
	}
	items = []int{1}
	items[0] = 2
}

func WriteAfterLoopBreak(record Record, enter bool) {
	items := []int{1}
	for enter {
		items = record.items
		break
	}
	items[0] = 2 // want "modify protection.Record through NewRecord"
}

func WriteAfterLoopContinueOrReturn(record Record, count, skip int) int {
	items := []int{1}
	for index := 0; index < count; index++ {
		if index == skip {
			continue
		}
		items = record.items
		return len(items)
	}
	items[0] = 2
	return items[0]
}

func WriteAfterLoopContinueOrBreak(record Record, count, skip int) int {
	items := []int{1}
	for index := 0; index < count; index++ {
		if index == skip {
			continue
		}
		items = record.items
		break
	}
	items[0] = 2 // want "modify protection.Record through NewRecord"
	return items[0]
}

func WriteAfterLoopContinueOrPanic(record Record, count, skip int) {
	items := []int{1}
	for index := 0; index < count; index++ {
		if index == skip {
			continue
		}
		items = record.items
		panic(len(items))
	}
	items[0] = 7
}

func WriteAfterRangeBreak(record Record, values []int) {
	items := []int{1}
	for range values {
		items = record.items
		break
	}
	items[0] = 2 // want "modify protection.Record through NewRecord"
}

func DetachBeforeLoopBreak(record Record) {
	items := record.items
	for {
		items = []int{1}
		break
	}
	items[0] = 2
}

func BreakSkipsLoopPost(record Record, enter bool) {
	items := []int{1}
	for ; enter; items = record.items {
		break
	}
	items[0] = 2
}

func UnreachableBreakLeavesBindingClean(record Record, enter bool) {
	items := []int{1}
	for enter {
		if false {
			items = record.items
			break
		}
		break
	}
	items[0] = 2
}

func BreakInsideSwitchDoesNotExitLoop(record Record, enter, selectCase bool) {
	items := []int{1}
	for enter {
		switch {
		case selectCase:
			items = record.items
			break
		}
		items = []int{1}
		break
	}
	items[0] = 2
}

func WriteLocalSliceAlias(record Record) {
	items := record.items
	items[0] = 7 // want "modify protection.Record through NewRecord"
	view := items[1:]
	copy(view, []int{8}) // want "modify protection.Record through NewRecord"
	items = slices.Clone(items)
	items[0] = 9
}

func WriteLocalMapAlias(record Record) {
	var keys = record.keys
	keys[0] = 1     // want "modify protection.Record through NewRecord"
	delete(keys, 0) // want "modify protection.Record through NewRecord"
	keys = maps.Clone(keys)
	keys[0] = 2
}

//domain:constructors NewLinkedRecord
type LinkedRecord struct { // want LinkedRecord:"requires constructors"
	groups   map[string][]int
	value    *int
	indirect **int
	node     *pointerNode
	pointers []*int
	byName   map[string]*int
	keys     map[*int]bool
	lists    [][]int
	mappings []map[int]int
	arrays   [1]*int
	arrayRef *[1]*int
	nested   struct{ values [1][]int }
	counts   [1]int
	empty    [0]*int
}

func NewLinkedRecord() LinkedRecord { return LinkedRecord{} }

type pointerNode struct{ value int }
type pointerView struct {
	value int `json:"value"`
}

func WriteAliasFromCheckedMapLookup(record LinkedRecord) {
	if items, ok := record.groups["active"]; ok {
		items[0] = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
}

func WriteIndependentMapValue(groups map[string][]int) {
	if items, ok := groups["active"]; ok {
		items[0] = 7
	}
}

func WriteAliasFromCheckedAssertion(record Record, independent any) {
	boxedItems := any(record.items)
	if items, ok := boxedItems.([]int); ok {
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
	var boxedKeys any = record.keys
	if keys, ok := boxedKeys.(map[int]int); ok {
		keys[0] = 7 // want "modify protection.Record through NewRecord"
	}
	if items, ok := independent.([]int); ok {
		items[0] = 7
	}
}

//domain:constructors newBoxedRecord
type boxedRecord struct{ value any } // want boxedRecord:"requires constructors"

func newBoxedRecord(value any) boxedRecord { return boxedRecord{value: value} }

//domain:constructors newBoxedSlice
type boxedSlice struct{ values []any } // want boxedSlice:"requires constructors"

func newBoxedSlice(values []any) boxedSlice { return boxedSlice{values: values} }

func WriteAliasFromSingleSliceAssertion(record boxedRecord) {
	record.value.([]int)[0] = 7 // want "modify protection.boxedRecord through newBoxedRecord"
	items := record.value.([]int)
	items[0] = 7 // want "modify protection.boxedRecord through newBoxedRecord"
}

func WriteAliasFromSingleMapAssertion(record boxedRecord) {
	delete(record.value.(map[int]int), 0) // want "modify protection.boxedRecord through newBoxedRecord"
}

func WriteIndependentAssertedSlice(independent any) {
	independent.([]int)[0] = 7
}

func WriteCopiedAssertedArray(record boxedRecord) {
	array := record.value.([1]int)
	array[0] = 7
}

func ReturnAssertedPointer(record LinkedRecord) *int {
	return any(record.value).(*int) // want "do not expose mutable contents of protection.LinkedRecord"
}

func ReturnIndependentAssertedPointer(value int) *int {
	return any(&value).(*int)
}

func ReturnProtectedArray(record LinkedRecord) [1]*int {
	return record.arrays // want "do not expose mutable contents of protection.LinkedRecord"
}

func ReturnProtectedStruct(record LinkedRecord) struct{ values [1][]int } {
	return record.nested // want "do not expose mutable contents of protection.LinkedRecord"
}

func ReturnScalarArray(record LinkedRecord) [1]int {
	return record.counts
}

func ReturnEmptyArray(record LinkedRecord) [0]*int {
	return record.empty
}

func WriteAliasFromCheckedFieldAssertion(record boxedRecord) {
	if items, ok := record.value.([]int); ok {
		items[0] = 7 // want "modify protection.boxedRecord through newBoxedRecord"
	}
	if keys, ok := record.value.(map[int]int); ok {
		keys[0] = 7 // want "modify protection.boxedRecord through newBoxedRecord"
	}
}

func WriteAliasFromCopiedInterface(record boxedRecord, independent any) {
	box := record.value
	box.([]int)[0] = 7 // want "modify protection.boxedRecord through newBoxedRecord"
	box = independent
	box.([]int)[0] = 7
}

func WriteAliasFromIndexedInterface(record boxedSlice, independent []any) {
	box := record.values[0]
	box.([]int)[0] = 7 // want "modify protection.boxedSlice through newBoxedSlice"
	box = independent[0]
	box.([]int)[0] = 7
}

func WriteAliasFromRangedInterface(record boxedSlice, independent []any) {
	for _, box := range record.values {
		box.([]int)[0] = 7 // want "modify protection.boxedSlice through newBoxedSlice"
	}
	for _, box := range independent {
		box.([]int)[0] = 7
	}
}

func WriteAliasFromAssertionToInterface(record Record, independent any) {
	box := any(record.items)
	copy := box.(any)
	copy.([]int)[0] = 7 // want "modify protection.Record through NewRecord"
	if copy, ok := box.(any); ok {
		copy.([]int)[0] = 7 // want "modify protection.Record through NewRecord"
	}
	copy = independent.(any)
	copy.([]int)[0] = 7
}

func WriteAliasFromBoxedSlice(record Record) {
	any(record.items).([]int)[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAliasFromTypeSwitch(record boxedRecord, independent any) {
	switch contents := record.value.(type) {
	case *int:
		*contents = 7 // want "modify protection.boxedRecord through newBoxedRecord"
	case []int:
		contents[0] = 7 // want "modify protection.boxedRecord through newBoxedRecord"
	case map[int]int:
		contents[0] = 7 // want "modify protection.boxedRecord through newBoxedRecord"
	}
	switch contents := independent.(type) {
	case *int:
		*contents = 7
	case []int:
		contents[0] = 7
	}
}

func WriteThroughArrayCopiedInTypeSwitch(record boxedRecord) {
	switch contents := record.value.(type) {
	case [1]*int:
		*contents[0] = 7 // want "(?s)rule: domainconstruct[.]field-write;.*operation: assignment; value: \"[*]contents\\[0\\]\""
		contents[0] = nil
	case [1]int:
		contents[0] = 7
	}
}

func ReturnArrayCaseAfterSlotReplacement(record boxedRecord, detach bool) [1]*int {
	switch contents := record.value.(type) {
	case [1]*int:
		if detach {
			contents[0] = nil
			return contents
		}
		return contents // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return; value: \"contents\""
	}
	return [1]*int{}
}

func WriteThroughStructCopiedInTypeSwitch(record boxedRecord) {
	switch contents := record.value.(type) {
	case struct{ Items []int }:
		contents.Items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write;.*operation: assignment; value: \"contents[.]Items\\[0\\]\""
		contents.Items = []int{1}
	}
}

type boxedFields struct{ Items, Other []int }

func WriteThroughSecondCaseCopy(record boxedRecord, independent any) {
	switch view := record.value.(type) {
	case boxedFields:
		local := view
		local.Items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment; value: \"local[.]Items\\[0\\]\""
		local.Items = []int{1}
	}
	switch view := independent.(type) {
	case boxedFields:
		local := view
		local.Items[0] = 7
	}
}

func WriteThroughAssertedCopy(record boxedRecord) {
	if view, ok := record.value.(boxedFields); ok {
		view.Items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment; value: \"view[.]Items\\[0\\]\""
	}
}

func ReturnCaseCopy(record boxedRecord) boxedFields {
	switch view := record.value.(type) {
	case boxedFields:
		return view // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return; value: \"view\""
	}
	return boxedFields{}
}

func ReturnCaseSlice(record boxedRecord) []int {
	switch view := record.value.(type) {
	case boxedFields:
		return view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return; value: \"view[.]Items\""
	}
	return nil
}

func WriteAfterReplacingCaseField(record boxedRecord) {
	switch view := record.value.(type) {
	case boxedFields:
		earlier := view
		view.Items = []int{1}
		view.Items[0] = 7
		view.Other[0] = 9    // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment; value: \"view[.]Other\\[0\\]\""
		earlier.Items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment; value: \"earlier[.]Items\\[0\\]\""
		copyAfter := view
		copyAfter.Items[0] = 7
		copyAfter.Other[0] = 9 // want "(?s)rule: domainconstruct[.]field-write; certainty: known;.*operation: assignment; value: \"copyAfter[.]Other\\[0\\]\""
	}
}

func ReturnCaseCopyWithReplacedFields(record boxedRecord, detach bool) boxedFields {
	switch view := record.value.(type) {
	case boxedFields:
		view.Other = nil
		if detach {
			view.Items = []int{1}
			return view
		}
		return view // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return; value: \"view\""
	}
	return boxedFields{}
}

func WriteAfterConditionalCaseFieldReplacement(record boxedRecord, detach bool) {
	switch view := record.value.(type) {
	case boxedFields:
		if detach {
			view.Items = []int{1}
		}
		view.Items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write; certainty: possible;.*operation: assignment; value: \"view[.]Items\\[0\\]\""
		if detach {
			view.Other = []int{1}
		} else {
			view.Other = make([]int, 1)
		}
		view.Other[0] = 9
	}
}

func WriteAliasFromTypeSwitchInitializer(record Record) {
	switch box := any(record.items); items := box.(type) {
	case []int:
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
}

func WriteAliasFromMultiTypeSwitch(record Record, independent any) {
	box := any(record.items)
	switch values := box.(type) {
	case []int, string:
		if items, ok := values.([]int); ok {
			items[0] = 7 // want "modify protection.Record through NewRecord"
		}
	}
	switch values := independent.(type) {
	case []int, string:
		if items, ok := values.([]int); ok {
			items[0] = 7
		}
	}
}

func WriteAliasFromDefaultTypeSwitch(record Record, independent any) {
	switch values := any(record.items).(type) {
	case nil, string:
		_ = values
	default:
		items := values.([]int)
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
	switch values := independent.(type) {
	case string:
		_ = values
	default:
		items := values.([]int)
		items[0] = 7
	}
}

func WriteAliasFromRange(record LinkedRecord, independent [][]int) {
	for _, list := range record.lists {
		list[0] = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
	for _, list := range record.groups {
		list[0] = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
	mappings := record.mappings
	for _, mapping := range mappings {
		mapping[0] = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
	for _, list := range independent {
		list[0] = 7
	}
	for _, list := range record.lists {
		list = []int{1}
		list[0] = 7
	}
}

func WritePointerFromRange(record LinkedRecord, independent []*int) {
	for _, pointer := range record.pointers {
		*pointer = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
	for _, pointer := range record.byName {
		*pointer = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
	for _, pointer := range independent {
		*pointer = 7
	}
}

func WritePointerFromArrayRange(record LinkedRecord, independent [1]*int) {
	for _, pointer := range record.arrays {
		*pointer = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
	for _, pointer := range record.arrayRef {
		*pointer = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
	for _, pointer := range independent {
		*pointer = 7
	}
}

func WritePointerKeyFromRange(record LinkedRecord, independent map[*int]bool) {
	for pointer := range record.keys {
		*pointer = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	}
	for pointer := range independent {
		*pointer = 7
	}
}

func WriteAliasAfterRange(record Record, count int) {
	items := record.items
	for range count {
		items = []int{1}
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
	items = []int{1}
	items[0] = 7
}

func WriteAliasAfterUnrelatedControlFlow(record Record, mode int, ready <-chan struct{}) {
	items := record.items
	switch mode {
	case 1:
		mode++
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
	select {
	case <-ready:
	default:
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
	for i := 0; i < mode; i++ {
		_ = i
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
	switch any(mode).(type) {
	case int:
		mode++
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterSwitchRebindsOneAlias(record Record, mode int) {
	items, keys := record.items, record.keys
	switch mode {
	case 0:
		items = []int{1}
	default:
		items = []int{2}
	}
	items[0] = 7
	keys[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterSwitchWithoutMatch(record Record, detach bool) {
	items := record.items
	switch {
	case detach:
		items = []int{1}
	}
	items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write;.*operation: assignment; value: \"items\\[0\\]\""
}

func WriteAfterExhaustiveBooleanSwitch(record Record, flag bool) {
	items := record.items
	switch flag {
	case true:
		items = []int{1}
	case false:
		items = []int{2}
	}
	items[0] = 7
}

func WriteAfterExhaustiveIf(record Record, flag bool) {
	items := record.items
	if flag {
		items = []int{1}
	} else {
		items = []int{2}
	}
	items[0] = 7
}

func WriteAfterBooleanSwitchCanRetain(record Record, flag bool) {
	items := record.items
	switch flag {
	case true:
		items = []int{1}
	}
	items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write;.*operation: assignment; value: \"items\\[0\\]\""
}

func WriteAfterImpossibleSwitchCase(record Record) {
	items := []int{1}
	const enabled = false
	switch {
	case enabled:
		items = record.items
	}
	items[0] = 7
}

func WriteAfterConstantSwitchWithDefaultFirst(record Record) {
	items := record.items
	switch 1 {
	default:
		items = record.items
	case 1:
		items = []int{1}
	}
	items[0] = 7
}

func WriteAfterFallthroughToImpossibleCase(record Record) {
	items := []int{1}
	switch {
	case true:
		fallthrough
	case false:
		items = record.items
	}
	items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write;.*operation: assignment; value: \"items\\[0\\]\""
}

func WriteAfterSwitchBreakOrDetach(record Record, mode int) {
	items := record.items
	switch mode {
	case 1:
		break
	default:
		items = []int{1}
	}
	items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write;.*operation: assignment; value: \"items\\[0\\]\""
}

func WriteAfterSwitchReturnOrDetach(record Record, mode int) {
	items := record.items
	switch mode {
	case 1:
		return
	default:
		items = []int{1}
	}
	items[0] = 7
}

func WriteAfterSwitchFallthrough(record Record, mode int) {
	items := []int{1}
	switch mode {
	case 1:
		items = record.items
		fallthrough
	default:
	}
	items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write;.*operation: assignment; value: \"items\\[0\\]\""
}

func WriteAfterSwitchBlockedOrDetach(record Record, mode int) {
	items := record.items
	switch mode {
	case 1:
		select {}
	default:
		items = []int{1}
	}
	items[0] = 7
}

func WriteAfterSelectWithDefault(record Record, replacements <-chan []int) {
	items := record.items
	select {
	case items = <-replacements:
	default:
	}
	items[0] = 7 // want "(?s)rule: domainconstruct[.]field-write;.*operation: assignment; value: \"items\\[0\\]\""
}

func WriteAfterSelectWithOnlyDetachingArm(record Record, ready <-chan struct{}) {
	items := record.items
	select {
	case <-ready:
		items = []int{1}
	}
	items[0] = 7
}

func WriteAfterSelectWithUnknownOrigin(record Record, replacements <-chan []int) {
	items := record.items
	select {
	case items = <-replacements:
	}
	items[0] = 7
}

func WriteOuterAliasInsideControlFlow(record Record, mode int, ready <-chan struct{}) {
	items := record.items
	switch mode {
	case 1:
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
	select {
	case <-ready:
		items[0] = 7 // want "modify protection.Record through NewRecord"
	default:
	}
	for i := 0; i < mode; i++ {
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
	switch any(mode).(type) {
	case int:
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
}

func WriteAliasOnSelectDefault(record Record, replacements <-chan []int) {
	items := record.items
	select {
	case items = <-replacements:
		items[0] = 7
	default:
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
}

func WriteAliasOnIndependentSwitchCase(record Record, mode int) {
	switch items := record.items; mode {
	case 1:
		items = []int{1}
		items[0] = 7
	default:
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
}

func WriteOuterAliasOnIndependentSwitchCase(record Record, mode int) {
	items := record.items
	switch mode {
	case 1:
		items = nil
	default:
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
}

func WriteFreshAliasInsideControlFlow(record Record, mode int) {
	items := record.items
	switch items = []int{1}; mode {
	case 1:
		items[0] = 7
	}
	items = record.items
	for items = []int{1}; mode > 0; mode-- {
		items[0] = 7
	}
}

func WriteAfterSwitchInitializer(record Record, mode int) {
	items := []int{1}
	switch items = record.items; mode {
	case 1:
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
	switch items = []int{1}; mode {
	case 1:
	}
	items[0] = 8
}

func WriteAfterTypeSwitchInitializer(record Record, mode any) {
	items := []int{1}
	switch items = record.items; mode.(type) {
	case int:
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterSwitchShadowsAlias(record Record, mode int) {
	items := []int{1}
	switch items := record.items; mode {
	case 1:
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
	items[0] = 8
}

func WriteAliasBoundByForInitializer(record Record, items []int, count int) {
	for items := record.items; count > 0; count-- {
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
	items[0] = 7
}

func WriteAliasCopiedByForInitializer(record Record, ready bool) {
	items := record.items
	for view := items; ready; items = nil {
		view[0] = 7 // want "modify protection.Record through NewRecord"
		ready = false
	}
}

func WriteFreshAliasInFor(record Record, ready bool) {
	items := record.items
	for items = []int{1}; ready; ready = false {
		items[0] = 7
	}
}

func WriteFreshAliasAfterUnenteredFor(record Record) {
	items := []int{1}
	for false {
		items = record.items
	}
	items[0] = 7
}

func WriteAliasBoundDuringRange(records []Record) {
	items := []int{1}
	for _, record := range records {
		items = record.items
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteIncomingAliasDuringRange(record Record, count int) {
	items := record.items
	for range count {
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
}

func WriteAfterRangeRebindReturns(records []Record) {
	items := []int{1}
	for _, record := range records {
		items = record.items
		return
	}
	items[0] = 7
}

//domain:constructors newAddressedAliasRecord
type addressedAliasRecord struct{ items []int } // want addressedAliasRecord:"requires constructors"

func newAddressedAliasRecord(record addressedAliasRecord, replace bool) func() {
	items := record.items
	_ = &items
	if replace {
		items = []int{1}
		return func() { items[0] = 7 }
	}
	return func() { items[0] = 7 } // want "modify protection.addressedAliasRecord through newAddressedAliasRecord"
}

func WriteAliasInsideSwitch(record Record, ready bool) {
	switch {
	case ready:
		items := record.items
		items[0] = 7 // want "modify protection.Record through NewRecord"
	default:
		items := []int{1}
		items[0] = 7
	}
}

func WriteAliasInsideSelect(record Record, ready <-chan struct{}) {
	select {
	case <-ready:
		var keys = record.keys
		keys[0] = 7 // want "modify protection.Record through NewRecord"
	default:
		keys := make(map[int]int)
		keys[0] = 7
	}
}

func WriteAliasesInsideBlocks(record Record, enabled bool) {
	items := record.items
	{
		items[0] = 7 // want "modify protection.Record through NewRecord"
	}
	items = record.items
	if enabled {
		items[0] = 8 // want "modify protection.Record through NewRecord"
	}
	if keys := record.keys; enabled {
		delete(keys, 0) // want "modify protection.Record through NewRecord"
	}
}

func RebindAliasesInsideIf(record Record, enabled bool) {
	items := record.items
	if enabled {
		items = []int{1}
		items[0] = 7
	} else {
		items[0] = 8 // want "modify protection.Record through NewRecord"
	}
	items = record.items
	if items = []int{1}; enabled {
		items[0] = 9
	}
}

func WriteAfterConstantCondition(record Record) {
	items := record.items
	if true {
		items = []int{1}
	}
	items[0] = 7
	items = record.items
	if false {
		items = []int{2}
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func ShadowAliasesInsideIf(record Record, enabled bool) {
	items := record.items
	if enabled {
		items := []int{1}
		items[0] = 7
	} else if enabled = !enabled; enabled {
		items[0] = 8 // want "modify protection.Record through NewRecord"
	}
}

func WriteUnchangedAliasesAfterBlocks(record Record, enabled bool) {
	items := record.items
	if enabled {
		items := []int{1}
		items[0] = 7
	}
	items[0] = 8 // want "modify protection.Record through NewRecord"
	keys := record.keys
	{
		_ = len(keys)
	}
	keys[0] = 1 // want "modify protection.Record through NewRecord"
}

func WriteAfterConditionalRebind(record Record, detach bool) {
	items := []int{1}
	{
		items = record.items
	}
	if detach {
		items = []int{2}
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterConditionalAttachment(record Record, attach bool) {
	items := []int{1}
	if attach {
		items = record.items
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterSelectingOwner(record Record, alternate LinkedRecord, choose bool) {
	var items []int
	if choose {
		items = record.items
	} else {
		items = alternate.groups["active"]
	}
	items[0] = 7 // want "modify protection\\.(Record through NewRecord|LinkedRecord through NewLinkedRecord)"
}

func WriteAfterIndependentRebind(record Record, enabled bool) {
	items := record.items
	if enabled {
		items = []int{1}
	} else {
		items = []int{2}
	}
	items[0] = 7
}

func WriteAfterReturningBranch(record Record, skip bool) {
	items := record.items
	if skip {
		return
	} else {
		items = []int{1}
	}
	items[0] = 7
}

func WriteAfterPanickingBranch(record Record, stop bool) {
	items := make([]int, 1)
	if stop {
		items = record.items
		panic("stop")
	}
	items[0] = 7
}

func WriteAfterShadowedPanic(record Record, stop bool, panic func(string)) {
	items := make([]int, 1)
	if stop {
		items = record.items
		panic("continue")
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterReturningNestedBlock(record Record, skip bool) {
	items := record.items
	if skip {
		{
			return
		}
	} else {
		items = []int{1}
	}
	items[0] = 7
}

func WriteAfterConditionallyReturningNestedBlock(record Record, skip, exit bool) {
	items := record.items
	if skip {
		{
			if exit {
				return
			}
		}
	} else {
		items = []int{1}
	}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterScopedAliasEscapes(record Record, enabled bool) {
	items := record.items
	if enabled {
		detach := func() { items = []int{1} }
		detach()
	} else {
		items = []int{2}
	}
	items[0] = 7
}

func SwapLocalAliases(record Record) {
	protected, independent := record.items, make([]int, 1)
	protected, independent = independent, protected
	protected[0] = 1
	independent[0] = 2 // want "modify protection.Record through NewRecord"
}

func LastAssignmentWinsForRepeatedTarget(record Record) {
	items := make([]int, 1)
	items, items = record.items, make([]int, 1)
	items[0] = 7
	items, items = make([]int, 1), record.items
	items[0] = 8 // want "modify protection.Record through NewRecord"
}

func ReturnLocalAlias(record Record) []int {
	items := record.items
	return items // want "do not expose mutable contents of protection.Record"
}

func ReturnBoxedAliases(record Record) (any, any) {
	return any(record.items), any(any(record.keys)) // want "do not expose mutable contents of protection.Record" "do not expose mutable contents of protection.Record"
}

func ReturnLocalBoxedAliases(record Record) (any, any) {
	type box any
	items := any(record.items)
	var keys box = record.keys
	return items, keys // want "do not expose mutable contents of protection.Record" "do not expose mutable contents of protection.Record"
}

func ReturnReboundLocalBox(record Record) any {
	items := any(record.items)
	items = slices.Clone(record.items)
	return items
}

type itemViewResult struct{ Items []int }

func ReturnOwnedLiteralMember(record Record) itemViewResult {
	return itemViewResult{Items: record.items} // want "do not expose mutable contents of protection.Record"
}

func ReturnBoxedNestedLiteralMember(record Record) any {
	return any(&struct{ View itemViewResult }{
		View: itemViewResult{Items: record.items}, // want "do not expose mutable contents of protection.Record"
	})
}

func ReturnClonedLiteralMember(record Record) itemViewResult {
	return itemViewResult{Items: slices.Clone(record.items)}
}

func ReturnOwnedPointer(record LinkedRecord) *int {
	return record.value // want "do not expose mutable contents of protection.LinkedRecord"
}

func WriteCopiedPointer(record LinkedRecord) {
	pointer := record.value
	copyOfPointer := pointer
	*copyOfPointer = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	copyOfPointer = new(int)
	*copyOfPointer = 8
}

func WriteDereferencedPointer(record LinkedRecord, independent **int) {
	pointer := *record.indirect
	*pointer = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	pointer = *independent
	*pointer = 8
}

func WriteThroughConvertedPointee(record LinkedRecord, independent *pointerNode) {
	view := (*pointerView)(record.node)
	view.value = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	view = (*pointerView)(independent)
	view.value = 8
}

func ReturnLocalPointerAlias(record LinkedRecord) *int {
	pointer := record.value
	return pointer // want "do not expose mutable contents of protection.LinkedRecord"
}

type intPointer *int

func WriteConvertedPointerAlias(record LinkedRecord, independent *int) {
	pointer := intPointer(record.value)
	*pointer = 7 // want "modify protection.LinkedRecord through NewLinkedRecord"
	pointer = intPointer(independent)
	*pointer = 8
}

func ReturnNewSliceAlias(record Record) *[]int {
	return new(record.items) // want "do not expose mutable contents of protection.Record"
}

func ReturnNewIndependentSlices() (*[]int, *[]int) {
	return new([]int), new([]int{1})
}

func AppendProtectedPointer(record LinkedRecord, independent *int) []*int {
	return append([]*int{independent}, record.value) // want "do not expose mutable contents of protection.LinkedRecord"
}

func AppendProtectedLiteralMember(record Record, independent []int) []itemViewResult {
	items := append([]itemViewResult(nil), itemViewResult{Items: record.items})
	return append(items, itemViewResult{Items: independent}) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: return"
}

func ReturnOwnedIndexedPointer(record LinkedRecord) *int {
	return record.pointers[0] // want "do not expose mutable contents of protection.LinkedRecord"
}

func ReturnOwnedMapPointer(record LinkedRecord) *int {
	return record.byName["value"] // want "do not expose mutable contents of protection.LinkedRecord"
}

func ReturnIndependentPointer(pointer *int) *int { return pointer }

func ReturnIndependentIndexedPointers(pointers []*int, byName map[string]*int) (*int, *int) {
	return pointers[0], byName["value"]
}

func ReturnIndependentBoxedStorage(record Record) (any, any) {
	return any(record.items[:0:0]), any(maps.Clone(record.keys))
}

func ReturnNamedSliceAlias(record Record) (items []int) {
	items = record.items
	return // want "do not expose mutable contents of protection.Record"
}

func ReturnNamedMapAlias(record Record) (keys map[int]int) {
	keys = record.keys
	return // want "do not expose mutable contents of protection.Record"
}

func ReturnReboundAlias(record Record) (items []int, keys map[int]int) {
	items, keys = record.items, record.keys
	items, keys = slices.Clone(items), maps.Clone(keys)
	return
}

func ReturnInaccessibleAlias(record Record) []int {
	items := record.items[:0:0]
	return items
}

func ReadLocalAliases(record Record, independent []int) {
	items := record.items
	_ = items[0]
	copy(independent, items)
	keys := record.keys
	_ = keys[0]
}

func TrackAliasAfterClosure(record Record) {
	_ = func() {}
	items := record.items
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAroundDirectClosureRebind(record Record) {
	items := record.items
	detach := func() { items = []int{1} }
	items[0] = 7 // want "modify protection.Record through NewRecord"
	detach()
	items[0] = 8
}

func WriteAfterDirectClosureAttaches(record Record) {
	items := []int{1}
	func() { items = record.items }()
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterNamedClosureAttaches(record Record) {
	items := []int{1}
	attach := func() { items = record.items }
	attach()
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteAfterCreatingAttachingClosure(record Record) {
	items := []int{1}
	_ = func() { items = record.items }
	items[0] = 7
}

//domain:constructors newCallbackRecord newCallbackRecordWithAlternate
type callbackRecord struct { // want callbackRecord:"requires constructors"
	items  []int
	update func()
}

func newCallbackRecord(items []int) callbackRecord {
	record := callbackRecord{items: items}
	alias := record.items
	alias[0] = 1
	fresh := []int{1}
	record.update = func() {
		alias[0] = 7 // want "modify protection.callbackRecord through newCallbackRecord"
		fresh[0] = 7
	}
	return record
}

func newCallbackRecordWithAlternate(items []int, alternate Record, choose bool) callbackRecord {
	record := callbackRecord{items: items}
	var alias []int
	if choose {
		alias = record.items
	} else {
		alias = alternate.items
	}
	alias[0] = 7 // want "modify protection.Record through NewRecord"
	return record
}

func RetainAliasBeforeDeferredRebind(record Record) {
	items := record.items
	reset := func() { items = nil }
	defer reset()
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func RetainAliasAfterUnusedClosure(record Record) {
	items := record.items
	_ = func() { items = nil }
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func RetainAliasAfterConditionalClosureRebind(record Record, replace bool) {
	items := record.items
	detach := func() {
		if replace {
			items = []int{1}
		}
	}
	detach()
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func RetainAliasAfterReassigningClosure(record Record, replace bool) {
	items := record.items
	detach := func() { items = []int{1} }
	if replace {
		detach = func() {}
	}
	detach()
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func WriteCapturedAliasBeforeRebind(record Record) {
	items := record.items
	func() {
		items[0] = 7 // want "modify protection.Record through NewRecord"
		items = []int{1}
		items[0] = 8
	}()
	items[0] = 9
}

func TrackAliasAfterAddressTaking(record Record) {
	items := record.items
	unrelated := []int{1}
	_ = &unrelated
	items[0] = 7 // want "modify protection.Record through NewRecord"
	view := record.items
	view[0] = 7 // want "modify protection.Record through NewRecord"
}

func CheckEachVariableInitializer(record Record) {
	var (
		items = record.items
		_     = copy(items, []int{7}) // want "modify protection.Record through NewRecord"
	)
}

type itemView []int
type keyView map[int]int

func (items *itemView) reset() { *items = nil }

//domain:constructors newResettableRecord
type resettableRecord struct{ items itemView } // want resettableRecord:"requires constructors"

func newResettableRecord(items itemView) resettableRecord { return resettableRecord{items} }

func CaptureProtectedMethodValue(record *resettableRecord) {
	reset := record.items.reset // want "do not expose mutable contents of protection.resettableRecord"
	reset()
}

func CaptureDetachedMethodValue(record *resettableRecord) {
	items := slices.Clone(record.items)
	reset := items.reset
	reset()
}

func ModifyThroughStorageConversions(record Record) {
	itemView(record.items)[0] = 7   // want "modify protection.Record through NewRecord"
	delete(keyView(record.keys), 0) // want "modify protection.Record through NewRecord"
	alias := itemView(record.items)
	alias[0] = 7 // want "modify protection.Record through NewRecord"
}

func ReturnConvertedSlice(record Record) []int {
	return itemView(record.items) // want "do not expose mutable contents of protection.Record"
}

func ReturnConvertedMap(record Record) map[int]int {
	return keyView(record.keys) // want "do not expose mutable contents of protection.Record"
}

func ReturnInaccessibleConvertedSlice(record Record) []int {
	return itemView(record.items[:0:0])
}

func ReturnConstrainedSliceView[S ~[]int](record Record) S {
	var items S = record.items
	return items[:] // want "do not expose mutable contents of protection.Record"
}

func ReturnInaccessibleConstrainedSliceView[S ~[]int](record Record) S {
	var items S = record.items
	return items[:0:0]
}

func ConvertConstrainedSliceToArray[S ~[]int](record Record) (*[1]int, [1]int, *[0]int) {
	var items S = record.items
	sharing := (*[1]int)(items) // want "do not expose mutable representation of protection.Record"
	copied := [1]int(items)
	empty := (*[0]int)(items)
	return sharing, copied, empty
}

func UnrelatedClosure(record Record) {
	items := record.items
	_ = func() {}
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func ReadOnlyClosure(record Record) {
	items := record.items
	observe := func() { _ = len(items) }
	observe()
	items[0] = 7 // want "modify protection.Record through NewRecord"
}

func ZeroCapacityArray(record Record) []int {
	return record.array[:0:0]
}

func ArrayRead(record Record) {
	dst := make([]int, 1)
	copy(dst, record.array[:])
	_ = len(record.array[:])
	_ = cap((record.array[:]))
}

func RetainArrayExposure(record Record) []int {
	return record.array[:] // want "do not expose mutable contents of protection.Record"
}

//domain:constructors newPointerTable
type pointerTable [1]*int // want pointerTable:"requires constructors"

func newPointerTable(p *int) pointerTable { return pointerTable{p} }

func CopyProtectedPointers(table *pointerTable, dst []*int) {
	copy(dst, table[:]) // want "do not expose mutable contents of protection.pointerTable"
}
