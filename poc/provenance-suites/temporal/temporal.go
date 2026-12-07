// Package temporal verifies append-only evidence-log updates and binds
// reached TypedEvidence identities to verified log positions.
package temporal

import (
	"context"
	"errors"
	"fmt"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

// ErrSecondOccurrence is returned when VerifyOccurrence is asked to bind
// an already observed evidence identity to a different inclusion.
var ErrSecondOccurrence = errors.New("evidence identity already bound to a different log occurrence")

type memo struct {
	inclusion protocol.EvidenceLogInclusion
	binding   protocol.VerifiedEvidenceLogBinding
}

type identityMemoLog struct {
	domain     protocol.LogDomainID
	checkpoint protocol.Checkpoint
	seen       map[protocol.Digest]memo
}

func newIdentityMemoLog(checkpoint protocol.Checkpoint, domain protocol.LogDomainID) *identityMemoLog {
	return &identityMemoLog{
		domain:     domain,
		checkpoint: checkpoint,
		seen:       make(map[protocol.Digest]memo),
	}
}

func (v *identityMemoLog) VerifyOccurrence(_ context.Context, evidence protocol.TypedEvidence, inclusion protocol.EvidenceLogInclusion) (protocol.VerifiedEvidenceLogBinding, error) {
	identity, err := evidence.Identity()
	if err != nil {
		return protocol.VerifiedEvidenceLogBinding{}, fmt.Errorf("%w: evidence identity: %v", protocol.ErrInvalidLogInclusion, err)
	}
	if memo, ok := v.seen[identity]; ok {
		if sameInclusion(memo.inclusion, inclusion) {
			return memo.binding, nil
		}
		return protocol.VerifiedEvidenceLogBinding{}, fmt.Errorf("%w: identity %s", ErrSecondOccurrence, identity)
	}
	if err := protocol.VerifyEvidenceLogInclusion(v.checkpoint, evidence, inclusion); err != nil {
		return protocol.VerifiedEvidenceLogBinding{}, err
	}
	binding := protocol.VerifiedEvidenceLogBinding{
		Position: protocol.LogPosition{
			Domain: v.domain,
			Index:  inclusion.Index,
		},
		Evidence: identity,
	}
	v.seen[identity] = memo{
		inclusion: inclusion,
		binding:   binding,
	}
	return binding, nil
}

func sameInclusion(a, b protocol.EvidenceLogInclusion) bool {
	if a.Domain != b.Domain || a.Index != b.Index || len(a.InclusionProof) != len(b.InclusionProof) {
		return false
	}
	for i := range a.InclusionProof {
		if a.InclusionProof[i] != b.InclusionProof[i] {
			return false
		}
	}
	return true
}
