package temporal

import (
	"context"
	"fmt"
	"maps"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

// PreparedLogs is a verified named checkpoint set and a verifier selecting only
// those concrete instances. NextState is installed before later semantic work.
type PreparedLogs struct {
	Log       protocol.OrderedLogEvidenceVerifier
	NextState map[protocol.LogDomainID]protocol.Checkpoint
}

// PrepareLogs validates all required log transitions under authenticated source
// configuration. It does not compare indices or roots belonging to different
// logs and does not accept courier-created namespaces. Item occurrences are
// checked independently when each statement is reached. From must equal the
// retained checkpoint exactly. An older From is stale even when its successor
// matches, lags, or forks the retained head. A newer From, same-size different
// From root, rollback from an exact From, or invalid consistency proof is invalid.
// Successful consistency progression is independent of later item rejection.
func PrepareLogs(retained map[protocol.LogDomainID]protocol.Checkpoint, updates []protocol.EvidenceLogUpdate, trust protocol.TrustConfiguration) (PreparedLogs, error) {
	next := maps.Clone(retained)
	if next == nil {
		next = make(map[protocol.LogDomainID]protocol.Checkpoint)
	}
	verifier := &namedLogs{logs: make(map[protocol.LogDomainID]*identityMemoLog, len(updates))}
	for _, update := range updates {
		if err := update.Domain.Validate(); err != nil {
			return PreparedLogs{}, err
		}
		authority, err := trust.Authority(update.Domain.Tenant.PrincipalAuthority)
		if err != nil {
			return PreparedLogs{}, err
		}
		expected, err := authority.EvidenceLog(update.Domain.Tenant)
		if err != nil || expected != update.Domain {
			return PreparedLogs{}, fmt.Errorf("%w: log namespace does not match authenticated source configuration", protocol.ErrInvalidLogUpdate)
		}
		if _, duplicate := verifier.logs[update.Domain]; duplicate {
			return PreparedLogs{}, fmt.Errorf("%w: duplicate log update", protocol.ErrInvalidLogUpdate)
		}
		previous, exists := retained[update.Domain]
		if !exists {
			previous = protocol.EmptyCheckpoint()
		}
		if update.From != previous {
			if update.From.Size < previous.Size {
				return PreparedLogs{}, fmt.Errorf("%w: From size %d precedes retained size %d for %v", protocol.ErrStaleState, update.From.Size, previous.Size, update.Domain)
			}
			return PreparedLogs{}, fmt.Errorf("%w: From differs from the retained checkpoint for its log", protocol.ErrInvalidLogUpdate)
		}
		if err := protocol.VerifyEvidenceLogUpdate(previous, update); err != nil {
			return PreparedLogs{}, err
		}
		next[update.Domain] = update.Checkpoint
		verifier.logs[update.Domain] = newIdentityMemoLog(update.Checkpoint, update.Domain)
	}
	return PreparedLogs{Log: verifier, NextState: next}, nil
}

type namedLogs struct {
	logs map[protocol.LogDomainID]*identityMemoLog
}

func (v *namedLogs) VerifyOccurrence(ctx context.Context, evidence protocol.TypedEvidence, inclusion protocol.EvidenceLogInclusion) (protocol.VerifiedEvidenceLogBinding, error) {
	log, exists := v.logs[inclusion.Domain]
	if !exists {
		return protocol.VerifiedEvidenceLogBinding{}, fmt.Errorf("%w: no prepared checkpoint for the item's concrete log", protocol.ErrInvalidLogInclusion)
	}
	return log.VerifyOccurrence(ctx, evidence, inclusion)
}
