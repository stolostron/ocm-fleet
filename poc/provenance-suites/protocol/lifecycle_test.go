package protocol

import (
	"context"
	"errors"
	"testing"
)

func TestLifecycleVerificationDistinguishesSemanticAndOperationalFailure(t *testing.T) {
	trust, evidence, scope := lifecycleFixture(t)
	for _, semantic := range []bool{true, false} {
		target := lifecycleTarget(evidence)
		target.verify = func(VerifyRequest) (AuthenticatedEvidence, error) {
			if semantic {
				return AuthenticatedEvidence{}, &LifecycleRejection{Cause: ErrVerificationFailed}
			}
			return AuthenticatedEvidence{}, errors.New("local key store unavailable")
		}
		checked, err := VerifyLifecycleStatement(context.Background(), itemFor(evidence), trust, func(ProvenanceType) (TargetAPI, bool) { return target, true }, defaultServices(), scope)
		if !semantic {
			if err == nil {
				t.Fatal("operational failure became an eligible semantic rejection")
			}
			continue
		}
		if err != nil || checked.Check.Rejection() == nil || checked.ObservedOccurrence == nil || checked.ObservedOccurrence.Position.Domain != testLogDomain() {
			t.Fatalf("semantic rejection = %+v, %v", checked, err)
		}
		if _, ok := checked.Check.Verified(); ok {
			t.Fatal("failed authentication exposed a verified result")
		}
	}
}

func TestLifecycleVerificationRejectsCommonAndUnownedPredicates(t *testing.T) {
	for _, predicate := range []PredicateType{PredicateTypeDeploymentV1, PredicateTypeManagedResourceV1, PredicateTypeFulfillmentRelationV1, PredicateTypeTrustConfigUpdateV1, "unowned/v1"} {
		t.Run(string(predicate), func(t *testing.T) {
			trust, evidence, scope := lifecycleFixture(t)
			target := lifecycleTarget(evidence)
			target.hints.Assertion.PredicateType = predicate
			if predicate != "unowned/v1" {
				// A plugin cannot claim a common predicate for its state phase.
				target.owns[predicate] = true
			}
			trust.AuthorityRegistry[0].DeliveryPolicies[0].Match.PredicateType = predicate
			target.verify = func(VerifyRequest) (AuthenticatedEvidence, error) {
				return AuthenticatedEvidence{}, &LifecycleRejection{Cause: ErrVerificationFailed}
			}
			_, err := VerifyLifecycleStatement(context.Background(), itemFor(evidence), trust, func(ProvenanceType) (TargetAPI, bool) { return target, true }, defaultServices(), scope)
			if !errors.Is(err, ErrUnknownPredicateType) || target.beginCalls != 0 {
				t.Fatalf("state phase admitted predicate %s: begins=%d, error=%v", predicate, target.beginCalls, err)
			}
		})
	}
}

func TestLifecycleValidityRejectionRequiresCorrectAuthentication(t *testing.T) {
	for _, wrongConfiguration := range []bool{false, true} {
		trust, evidence, scope := lifecycleFixture(t)
		target := lifecycleTarget(evidence)
		target.finish = func(VerifiedProvenanceTemporalInputs) (ProvenanceAuthenticationResult, error) {
			auth := successfulEvidence(t, trust, evidence)
			auth.PredicateType = lifecycleTestPredicate
			assertion := TypedAssertion{PredicateType: lifecycleTestPredicate, Bytes: []byte(`{"ok":true}`)}
			auth.ContentDigest, _ = assertion.Digest()
			if wrongConfiguration {
				auth.ProfileConfigDigest = "wrong-configuration"
			}
			return ProvenanceAuthenticationResult{
				Authenticated: auth, Assertion: assertion,
				// The observed occurrence is 7; establishment at 9 rejects it.
				Established: []AuthenticatedTemporalConstraint{{Boundary: AuthenticatedTemporalBoundary{Log: &AuthenticatedLogBoundary{Position: LogPosition{Domain: testLogDomain(), Index: 9}}}}},
			}, nil
		}
		checked, err := VerifyLifecycleStatement(context.Background(), itemFor(evidence), trust, func(ProvenanceType) (TargetAPI, bool) { return target, true }, defaultServices(), scope)
		if wrongConfiguration {
			if !errors.Is(err, ErrPolicyReevaluation) {
				t.Fatalf("misbound native result became a principal exception: check=%+v, error=%v", checked, err)
			}
		} else if err != nil || checked.Check.Rejection() == nil {
			t.Fatalf("authenticated temporal rejection = %+v, %v", checked, err)
		}
	}
}

const lifecycleTestPredicate PredicateType = "test/enrollment/v1"

func lifecycleFixture(t *testing.T) (TrustConfiguration, TypedEvidence, ProfileStateScope) {
	t.Helper()
	trust, evidence := selectionFixture(t)
	authority := &trust.AuthorityRegistry[0]
	authority.ProvenanceProfiles[0].StateLineage = "initial"
	authority.DeliveryPolicies[0].Match.PredicateType = lifecycleTestPredicate
	authority.DeliveryPolicies[0].Profiles = []Digest{profileDigest(authority.ProvenanceProfiles[0])}
	return trust, evidence, ProfileStateScope{Source: testLogDomain().Tenant, Lineage: "initial"}
}

func lifecycleTarget(evidence TypedEvidence) *stubTarget {
	return &stubTarget{
		pt:    evidence.ProvenanceType,
		hints: TentativeHints{Scheme: testLogDomain().Tenant.Scheme, Authority: testLogDomain().Tenant.Authority, Subject: "alice", Assertion: TypedAssertion{PredicateType: lifecycleTestPredicate}},
		owns:  map[PredicateType]bool{lifecycleTestPredicate: true},
	}
}
