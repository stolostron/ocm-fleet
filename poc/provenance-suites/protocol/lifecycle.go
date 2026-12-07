package protocol

import (
	"context"
	"errors"
	"fmt"
)

// LifecycleVerification is a common-checked state-phase input. An independently
// verified occurrence can accompany rejected provenance without becoming an
// authenticated subject fact. Authority and Profile are locally resolved owner
// configuration; they never come from a couriered anchor selector.
type LifecycleVerification struct {
	Check              LifecycleCheck
	ObservedOccurrence *VerifiedEvidenceLogBinding
	Authority          AuthorityConfig
	Profile            ProfileConfig
}

// VerifyLifecycleStatement uses ordinary first-match source policy and ordered
// profile selection, restricted to the authenticated state lineage being updated.
// Only explicit native semantic rejection or post-authentication validity failure
// can become an exception candidate. Missing prerequisites and operational errors
// abort. No successful result is manufactured for a rejected statement.
func VerifyLifecycleStatement(ctx context.Context, item Item, trust TrustConfiguration, lookup TargetLookup, temporal TemporalVerificationServices, scope ProfileStateScope) (LifecycleVerification, error) {
	if err := scope.Validate(); err != nil {
		return LifecycleVerification{}, err
	}
	if err := ctx.Err(); err != nil {
		return LifecycleVerification{}, err
	}
	if lookup == nil {
		return LifecycleVerification{}, ErrUnknownProvenanceType
	}
	verifier, installed := lookup(item.Evidence.ProvenanceType)
	if !installed || verifier == nil || verifier.ProvenanceType() != item.Evidence.ProvenanceType {
		return LifecycleVerification{}, ErrUnknownProvenanceType
	}
	hints, err := verifier.ParseHints(cloneTypedEvidence(item.Evidence))
	if err != nil {
		return LifecycleVerification{}, err
	}
	switch hints.Assertion.PredicateType {
	case PredicateTypeDeploymentV1, PredicateTypeManagedResourceV1, PredicateTypeFulfillmentRelationV1, PredicateTypeTrustConfigUpdateV1:
		return LifecycleVerification{}, fmt.Errorf("%w: common predicate cannot advance profile state", ErrUnknownPredicateType)
	}
	if !verifier.Owns(hints.Assertion.PredicateType) {
		return LifecycleVerification{}, fmt.Errorf("%w: profile does not own lifecycle predicate", ErrUnknownPredicateType)
	}
	authority, policyIndex, err := trust.selectPolicy(hints)
	if err != nil {
		return LifecycleVerification{}, err
	}
	policy := authority.DeliveryPolicies[policyIndex]
	if err := checkProvenanceRequirement(policy); err != nil {
		return LifecycleVerification{}, err
	}
	domain, err := authority.EvidenceLog(Tenant{PrincipalAuthority: authority.PrincipalAuthority, Partition: hints.TenantPartition})
	if err != nil || domain.Tenant != scope.Source {
		return LifecycleVerification{}, fmt.Errorf("%w: lifecycle source does not own the state namespace", ErrPolicyReevaluation)
	}
	position, err := verifyItemOccurrence(ctx, item, temporal, EvidenceLogRequirement{Domain: domain, Required: policy.RequireEvidenceLog || verifier.RequiresEvidenceLog()})
	if err != nil {
		return LifecycleVerification{}, err
	}
	var observed *VerifiedEvidenceLogBinding
	if position != nil {
		identity, err := item.Evidence.Identity()
		if err != nil {
			return LifecycleVerification{}, err
		}
		observed = &VerifiedEvidenceLogBinding{Position: *position, Evidence: identity}
	}
	profiles, err := authority.ResolveProfiles(policy.Profiles)
	if err != nil {
		return LifecycleVerification{}, err
	}
	var last error
	var operational error
	var rejectedProfile ProfileConfig
	for _, profile := range profiles {
		if profile.ProvenanceType != item.Evidence.ProvenanceType || profile.StateLineage != scope.Lineage {
			continue
		}
		result, err := verifyCandidate(ctx, verifier, item, candidatePolicy{hints: hints, authority: authority, index: policyIndex, profile: profile}, temporal)
		if err == nil {
			return LifecycleVerification{Check: VerifiedLifecycle(result), ObservedOccurrence: observed, Authority: cloneAuthorityConfig(authority), Profile: cloneProfileConfig(profile)}, nil
		}
		var misbound *candidateAuthenticationError
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errPreparedTimestampLimit) || errors.As(err, &misbound) {
			return LifecycleVerification{}, err
		}
		var native *LifecycleRejection
		var validity *candidateValidityRejection
		if !errors.As(err, &native) && !errors.As(err, &validity) {
			operational = errors.Join(operational, err)
			continue
		}
		last, rejectedProfile = err, profile
	}
	if operational != nil {
		return LifecycleVerification{}, operational
	}
	if last == nil {
		return LifecycleVerification{}, fmt.Errorf("%w: no configured profile owns state lineage %q", ErrNoSuccessfulProfile, scope.Lineage)
	}
	return LifecycleVerification{
		Check:              RejectedLifecycle(NewFailure(FailureRejected, last.Error(), last)),
		ObservedOccurrence: observed,
		Authority:          cloneAuthorityConfig(authority),
		Profile:            cloneProfileConfig(rejectedProfile),
	}, nil
}

// candidateValidityRejection records only a failure classification after Finish.
// It deliberately carries no authenticated content or successful result.
type candidateValidityRejection struct{ cause error }

func (e *candidateValidityRejection) Error() string { return e.cause.Error() }
func (e *candidateValidityRejection) Unwrap() error { return e.cause }
