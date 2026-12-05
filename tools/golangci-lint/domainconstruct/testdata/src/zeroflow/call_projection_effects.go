package zeroflow

import "errors"

type projectedPayload struct{ Value ID }

func resetProjectedPayload(p *projectedPayload)      { p.Value = "" } // want "certainty: known"
func fillProjectedPayload(p *projectedPayload) error { p.Value = "ok"; return nil }
func fillPackedPayload(ps ...*projectedPayload)      { ps[0].Value = "ok" }
func observeComparison(bool)                         {}
func resetThenFillOtherParameter(a, b *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	resetProjectedPayload(a)
	fillProjectedPayload(b)
	return a.Value, errors.New("failed")
}

func resetThenFillPackedParameter(a *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	resetProjectedPayload(a)
	fillPackedPayload(a)
	return a.Value, errors.New("failed")
}

func resetThenFillInComparison(a *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	resetProjectedPayload(a)
	observeComparison(fillProjectedPayload(a) == nil)
	return a.Value, errors.New("failed")
}

func CheckFailureWithAliasedParameters() {
	row := projectedPayload{Value: "seed"}
	value, err := resetThenFillOtherParameter(&row, &row, false)
	if err != nil {
		Accept(value) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	}
}

func CheckFailureWithPackedParameter() {
	row := projectedPayload{Value: "seed"}
	value, err := resetThenFillPackedParameter(&row, false)
	if err != nil {
		Accept(value) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	}
}

func CheckFailureWithMutationInComparison() {
	row := projectedPayload{Value: "seed"}
	value, err := resetThenFillInComparison(&row, false)
	if err != nil {
		Accept(value) // want "(?s)rule: domainzero[.]invalid-zero; certainty: possible;.*operation: argument"
	}
}

func resetWithDisjointWrite(a *projectedPayload, early bool) (ID, error) {
	if early {
		return "", errors.New("early")
	}
	b := new(projectedPayload{Value: "seed"})
	resetProjectedPayload(a)
	fillProjectedPayload(b)
	return a.Value, errors.New("failed")
}

func CheckFailureAfterDisjointWrite() {
	row := projectedPayload{Value: "seed"}
	value, err := resetWithDisjointWrite(&row, false)
	if err != nil {
		Accept(value) // want "(?s)rule: domainzero[.]invalid-zero; certainty: known;.*operation: argument"
	}
}
