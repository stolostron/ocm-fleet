package presenceclient

import "presenceflow"

func CheckedConcreteWrapper(found bool, err error) {
	id, err := presenceflow.DropPresence(found, err)
	if err == nil {
		presenceflow.Use(id)
	}
}

func CheckedGenericWrapper(value presenceflow.ID, found bool, err error) {
	id, err := presenceflow.DropGenericPresence[presenceflow.ID](value, found, err) // want "reason: unchecked-presence"
	if err == nil {
		presenceflow.Use(id)
	}
}

func CheckedGenericRelay(value presenceflow.ID, found bool, err error) {
	id, err := presenceflow.RelayGenericDrop(value, found, err) // want "(?s)reason: unchecked-presence.*operation: call"
	if err == nil {
		presenceflow.Use(id)
	}
}

func CheckedBoundRelays(value presenceflow.ID, found bool, err error) {
	id, err := presenceflow.RelayBoundDrop(value, found, err) // want "(?s)reason: unchecked-presence.*operation: call"
	if err == nil {
		presenceflow.Use(id)
	}
	id, err = presenceflow.RelayNamedDrop(value, found, err) // want "(?s)reason: unchecked-presence.*operation: call"
	if err == nil {
		presenceflow.Use(id)
	}
	id, err = presenceflow.ReplaceBoundDrop(value, found, err)
	if err == nil {
		presenceflow.Use(id)
	}
}

func CheckedAssembledAndBoundBoxes(value presenceflow.ID, found bool, err error) {
	box, err := presenceflow.RelayBoundBox(value, found, err, value) // want "(?s)reason: unchecked-presence.*operation: call.*path: \"Value\""
	if err == nil {
		presenceflow.Use(box.Value)
	}
	box, err = presenceflow.DropIntoAssembledBox(value, found, err, value) // want "(?s)reason: unchecked-presence.*operation: call.*path: \"Value\""
	if err == nil {
		presenceflow.Use(box.Value)
	}
	box, err = presenceflow.RepairAssembledBox(value, found, err, value)
	if err == nil {
		presenceflow.Use(box.Value)
	}
}

func CheckedGenericBoxes(value presenceflow.ID, found bool, err error) {
	box, err := presenceflow.DropIntoResultBox(value, found, err, value) // want "(?s)reason: unchecked-presence.*operation: call.*path: \"Value\""
	if err == nil {
		presenceflow.Use(box.Value)
	}
	box, err = presenceflow.RelayResultBox(value, found, err, value) // want "(?s)reason: unchecked-presence.*operation: call.*path: \"Value\""
	if err == nil {
		presenceflow.Use(box.Value)
	}
	box, err = presenceflow.DropIntoLocalBox(value, found, err, value) // want "(?s)reason: unchecked-presence.*operation: call.*path: \"Value\""
	if err == nil {
		presenceflow.Use(box.Value)
	}
}

func CheckedSafeBoxes(value presenceflow.ID, found bool, err error) {
	box, err := presenceflow.DefaultMissingInBox(value, found, err, value)
	if err == nil {
		presenceflow.Use(box.Value)
	}
	box, present, err := presenceflow.ForwardBoxStatuses(value, found, err, value)
	if err == nil && present {
		presenceflow.Use(box.Value)
	}
	box, err = presenceflow.DropIntoConcreteBox(found, err, value)
	if err == nil {
		presenceflow.Use(box.Value)
	}
}

func UncheckedErrorInBox(value presenceflow.ID, found bool, err error) {
	box, _ := presenceflow.DropIntoResultBox(value, found, err, value) // want "(?s)reason: unchecked-presence.*operation: call.*path: \"Value\""
	presenceflow.Use(box.Value)                                        // want "reason: unchecked-error"
}

func CheckedBoxWithValidZero(value presenceflow.Total, context presenceflow.ID, found bool, err error) {
	box, err := presenceflow.DropIntoResultBox(value, found, err, context)
	if err == nil {
		presenceflow.UseTotal(box.Value)
		presenceflow.Use(box.Context)
	}
}

func CheckedCopiedStatuses(value presenceflow.ID, found bool, err error) {
	id, present, err := presenceflow.ForwardCopiedFlag(value, found, err)
	if err == nil && present {
		presenceflow.Use(id)
	}
	id, present, err = presenceflow.ForwardCopiedError(value, found, err)
	if err == nil && present {
		presenceflow.Use(id)
	}
	id, err = presenceflow.CheckCopiedFlag(value, found, err)
	if err == nil {
		presenceflow.Use(id)
	}
}

func CheckedBoxedAndBooleanPresence(value presenceflow.ID, found bool) {
	id := presenceflow.CheckBoxedPresence(value, found) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: unchecked-presence.*operation: call;"
	presenceflow.Use(id)
	presenceflow.Use(presenceflow.CheckBooleanPresence(value, found))
}

func CheckedReplacedStatus(value presenceflow.ID, found bool, err error, replace bool) {
	id, present, err := presenceflow.ForwardReplacedFlag(value, found, err, replace) // want "reason: unchecked-presence"
	if err == nil && present {
		presenceflow.Use(id)
	}
}

func InferredGenericWrapper(value presenceflow.ID, found bool, err error) {
	id, _ := presenceflow.DropGenericPresence(value, found, err) // want "reason: unchecked-presence"
	presenceflow.Use(id)                                         // want "reason: unchecked-error"
}

func CheckedPresenceAfterGenericDrop(value presenceflow.ID, found bool, err error) {
	id, present := presenceflow.DropGenericError(value, found, err) // want "reason: unchecked-error"
	if present {
		presenceflow.Use(id)
	}
}

func CheckedForwardedStatuses(value presenceflow.ID, found bool, err error) {
	id, present, err := presenceflow.ForwardGenericStatuses(value, found, err)
	if err == nil && present {
		presenceflow.Use(id)
	}
}

func GenericWrapperWithValidZero(value presenceflow.Total, found bool, err error) {
	total, err := presenceflow.DropGenericPresence(value, found, err)
	if err == nil {
		presenceflow.UseTotal(total)
	}
	total, err = presenceflow.RelayGenericDrop(value, found, err)
	if err == nil {
		presenceflow.UseTotal(total)
	}
}

func ImportedChecked(found bool, err error) {
	id, ok, err := presenceflow.LookupError(found, err)
	if err == nil && ok {
		presenceflow.Use(id)
	}
}

func ImportedUnchecked(found bool, err error) {
	id, _, err := presenceflow.LookupError(found, err)
	if err == nil {
		presenceflow.Use(id) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: unchecked-presence.*operation: argument"
	}
}

func ImportedUncheckedError(found bool, err error) {
	id, ok, _ := presenceflow.LookupError(found, err)
	if ok {
		presenceflow.Use(id) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible; reason: unchecked-error.*operation: argument"
	}
}

func ImportedInterface(provider presenceflow.Provider) {
	id, ok, err := provider.Lookup("key")
	if err == nil && ok {
		presenceflow.Use(id)
	}
}

func ImportedUncheckedInterface(provider presenceflow.Provider) {
	id, _, err := provider.Lookup("key")
	if err == nil {
		presenceflow.Use(id) // want "reason: unchecked-presence"
	}
}

func ImportedConcrete(registry presenceflow.Registry) {
	id, _, err := registry.Lookup("key")
	if err == nil {
		presenceflow.Use(id) // want "reason: unchecked-presence"
	}
}

//domain:presence
func ImportedForward(found bool, err error) (presenceflow.ID, bool, error) {
	return presenceflow.LookupError(found, err)
}

func ImportedBoxed() {
	value, _ := presenceflow.BoxedMissing()
	presenceflow.UseAny(value) // want "reason: unchecked-presence"
}

//domain:presence
func ForwardBoxedLookup(value presenceflow.ID, found bool) (any, bool) {
	return presenceflow.BoxedLookup(value, found)
}

func DiscardBoxedLookupPresence(value presenceflow.ID, found bool) {
	direct, _ := presenceflow.BoxedLookup(value, found)
	presenceflow.UseAny(direct)
	forwarded, _ := ForwardBoxedLookup(value, found)
	presenceflow.UseAny(forwarded)
}

func ImportedGeneric(found bool) {
	id, ok := presenceflow.GenericLookup(presenceflow.NewID("present"), found)
	if ok {
		presenceflow.Use(id)
	}
}

func ImportedGenericInvalid() {
	id, ok := presenceflow.GenericInvalid[presenceflow.ID]()
	if ok {
		presenceflow.Use(id) // want "reason: zero-value"
	}
}

func CheckStatusExpressions(value presenceflow.ID, found bool, err error) {
	presenceflow.Use(presenceflow.CheckComparedPresence(value, found))
	presenceflow.Use(presenceflow.CheckReversedPresence(value, found))
	presenceflow.Use(presenceflow.CheckCombinedStatus(value, found, err))
	presenceflow.Use(presenceflow.CheckNestedStatus(value, found, err))
}

func DropDistinctFields(value presenceflow.ID, first, second bool) {
	_ = presenceflow.DropIndependentFields(value, first, second) // want "(?s)reason: unchecked-presence.*operation: call.*path: \"A\"" "(?s)reason: unchecked-presence.*operation: call.*path: \"B\""
	_ = presenceflow.DropIntoResultLiteral(value, first)         // want "(?s)reason: unchecked-presence.*operation: call.*path: \"A\""
}

func CheckStructuredFailure(value presenceflow.ID, fail bool) {
	presenceflow.Use(presenceflow.DropStructuredFailure(value, fail)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	presenceflow.Use(presenceflow.CheckStructuredFailure(value, fail))
}

func ZeroAfterProjectionMutation() {
	record := &presenceflow.RawRecord{Raw: "ready", Other: "valid"}
	presenceflow.Use(presenceflow.RestoreAfterClear[presenceflow.ID](record)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: argument"
}

func CleanReadOnlyProjection() {
	record := &presenceflow.RawRecord{Raw: "ready", Other: "valid"}
	presenceflow.Use(presenceflow.RestoreAfterRead[presenceflow.ID](record))
	sibling := &presenceflow.RawRecord{Raw: "ready", Other: "valid"}
	presenceflow.Use(presenceflow.RestoreUnchangedSibling[presenceflow.ID](sibling))
}

func CheckProjectionAfterCallbacks(edit func(*presenceflow.RawRecord), observe func(string)) {
	presenceflow.Use(presenceflow.RestoreAfterCallback[presenceflow.ID](&presenceflow.RawRecord{Raw: "ready"}, edit))               // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	presenceflow.Use(presenceflow.RestoreAfterUnrelatedCallback[presenceflow.ID](&presenceflow.RawRecord{Raw: "ready"}, observe))   // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: argument"
	presenceflow.Use(presenceflow.RestoreAfterResetFollowingCallback[presenceflow.ID](&presenceflow.RawRecord{Raw: "ready"}, edit)) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: argument"
	presenceflow.Use(presenceflow.RestoreAfterCallbackWithoutZero[presenceflow.ID](&presenceflow.RawRecord{Raw: "ready"}, edit))
}
