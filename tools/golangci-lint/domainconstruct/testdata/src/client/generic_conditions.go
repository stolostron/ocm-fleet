package client

import "presenceflow"

func CheckGenericConditions(raw string, value presenceflow.ID) {
	_ = presenceflow.ConstructInCondition(raw, value) // want "construct presenceflow.ID through NewID"
	_ = presenceflow.ObserveInCondition(raw, value)
	_ = presenceflow.SkipConstructionInCondition(raw, value)
}

func CheckProjectionConstruction() {
	record := &presenceflow.RawRecord{Raw: "ready", Other: "valid"}
	_ = presenceflow.RestoreAfterClear[presenceflow.ID](record) // want "construct presenceflow.ID through NewID"
	_ = presenceflow.RestoreAfterRead[presenceflow.ID](record)  // want "construct presenceflow.ID through NewID"
}

func CheckGenericPredicates(raw string, value presenceflow.ID) {
	_ = presenceflow.ConstructInPredicate(raw, value) // want "construct presenceflow.ID through NewID"
	_ = presenceflow.ObserveInPredicate(raw, value)
	_ = presenceflow.SkipConstructionInPredicate(raw, value)
}
