package zeroflow

import "errors"

func failureAfterNegatedComparison(a *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	resetProjectedPayload(a)
	observeComparison(!(fillProjectedPayload(a) != nil))
	return a.Value, errors.New("failed")
}

func failureAfterNamedNegatedComparison(a *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	resetProjectedPayload(a)
	ok := !(fillProjectedPayload(a) != nil)
	observeComparison(ok)
	return a.Value, errors.New("failed")
}

func CheckFailureAfterNegatedComparison() {
	row := projectedPayload{Value: "seed"}
	v, err := failureAfterNegatedComparison(&row, false)
	if err != nil {
		Accept(v) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	}
}

func CheckFailureAfterNamedNegatedComparison() {
	row := projectedPayload{Value: "seed"}
	v, err := failureAfterNamedNegatedComparison(&row, false)
	if err != nil {
		Accept(v) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	}
}

func refreshProjectedPayload(p *projectedPayload) bool { p.Value = "ok"; return true }
func failureAfterNegatedCall(a *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	resetProjectedPayload(a)
	observeComparison(!refreshProjectedPayload(a))
	return a.Value, errors.New("failed")
}

func CheckFailureAfterNegatedCall() {
	row := projectedPayload{Value: "seed"}
	v, err := failureAfterNegatedCall(&row, false)
	if err != nil {
		Accept(v) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	}
}

func failureAfterVariadicSliceWrite(a *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	resetProjectedPayload(a)
	ps := []*projectedPayload{a}
	fillPackedPayload(ps...)
	return a.Value, errors.New("failed")
}

func readProjectedPayloads(ps ...*projectedPayload) {}
func failureAfterReadOnlyVariadicSlice(a *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	resetProjectedPayload(a)
	ps := []*projectedPayload{a}
	readProjectedPayloads(ps...)
	return a.Value, errors.New("failed")
}

func CheckFailuresAfterVariadicSlice() {
	row := projectedPayload{Value: "seed"}
	v, err := failureAfterVariadicSliceWrite(&row, false)
	if err != nil {
		Accept(v) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	}
	v, err = failureAfterReadOnlyVariadicSlice(&row, false)
	if err != nil {
		Accept(v) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: argument"
	}
}
