package directkey

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

// EnrollmentTransition is a prepared direct-key enrollment. Only this package
// can construct it. CommitEnrollment is infallible and must run inside the
// resource manager's serialized accept.
type EnrollmentTransition struct {
	principal protocol.Principal
	publicKey []byte
}

// Manager is the direct-key/v1 resource-manager API. It retains a couriered
// public-key map used only for the RM's own request decision. That map is not
// target trust state. Immutable TypedEvidence lives in the common RM
// repository, not here.
type Manager struct {
	mu   sync.Mutex
	keys map[protocol.Principal][]byte
}

// NewManager returns an empty resource-manager profile implementation.
func NewManager() *Manager {
	return &Manager{
		keys: make(map[protocol.Principal][]byte),
	}
}

// ProvenanceType implements protocol.ResourceManagerAPI.
func (m *Manager) ProvenanceType() protocol.ProvenanceType {
	return protocol.ProvenanceTypeDirectKeyV1
}

// BeginSupportAssembly prepares empty support once for each evidence object.
// The verifier's retained public-key mapping is the verification material;
// couriered support never establishes a public key or replaces that mapping.
func (m *Manager) BeginSupportAssembly(ctx context.Context, request protocol.SupportAssemblyRequest) (protocol.SupportAssemblySession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	session := &supportAssembly{support: make(map[protocol.EvidenceRef]protocol.SupportMaterial)}
	for _, evidence := range request.Evidence {
		if evidence.ProvenanceType != m.ProvenanceType() {
			return nil, fmt.Errorf("%w: %s", protocol.ErrUnknownProvenanceType, evidence.ProvenanceType)
		}
		ref, err := evidence.Reference()
		if err != nil {
			return nil, err
		}
		session.support[ref] = protocol.SupportMaterial{MediaType: evidence.MediaType}
	}
	return session, nil
}

// ObserveDelivery has no cursor to retain for direct-key/v1.
func (m *Manager) ObserveDelivery(context.Context, protocol.DeliveryFeedback) error { return nil }

// PrepareEnrollment validates enrollment evidence and returns an infallible
// transition. It does not retain the public-key mapping.
func (m *Manager) PrepareEnrollment(evidence protocol.TypedEvidence) (EnrollmentTransition, error) {
	if evidence.MediaType != MediaTypeEnrollment {
		return EnrollmentTransition{}, fmt.Errorf("%w: enrollment requires %s", protocol.ErrUnknownMediaType, MediaTypeEnrollment)
	}
	if err := m.CheckEnrollment(evidence); err != nil {
		return EnrollmentTransition{}, err
	}
	body, err := parseEnrollment(evidence)
	if err != nil {
		return EnrollmentTransition{}, err
	}
	return EnrollmentTransition{
		principal: body.Principal,
		publicKey: append([]byte(nil), body.PublicKey...),
	}, nil
}

// CommitEnrollment records the prepared public-key mapping. It is infallible
// after PrepareEnrollment under the RM accept lock: a conflicting principal
// mapping must already have been rejected, so this write cannot fail.
func (m *Manager) CommitEnrollment(transition EnrollmentTransition) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys[transition.principal] = append([]byte(nil), transition.publicKey...)
}

// Enroll prepares and commits enrollment without RM evidence-log
// registration. Tests that only exercise the profile courier map use it.
func (m *Manager) Enroll(evidence protocol.TypedEvidence) error {
	transition, err := m.PrepareEnrollment(evidence)
	if err != nil {
		return err
	}
	m.CommitEnrollment(transition)
	return nil
}

// PublicKey returns the couriered public key for principal, if present.
func (m *Manager) PublicKey(principal protocol.Principal) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.keys[principal]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), key...), true
}

// ParseHints reads tentative policy-selection fields without authentication.
func (m *Manager) ParseHints(evidence protocol.TypedEvidence) (protocol.TentativeHints, error) {
	return ParseHints(evidence)
}

// RequiresEvidenceLog reports that direct-key has no intrinsic ordering need.
func (m *Manager) RequiresEvidenceLog() bool { return false }

type supportAssembly struct {
	support map[protocol.EvidenceRef]protocol.SupportMaterial
	closed  bool
}

func (s *supportAssembly) Assemble(ctx context.Context, recipients []protocol.AssemblyRecipient) (protocol.SupportAssemblyResult, error) {
	if err := ctx.Err(); err != nil {
		return protocol.SupportAssemblyResult{}, err
	}
	if s.closed {
		return protocol.SupportAssemblyResult{}, fmt.Errorf("support assembly is closed")
	}
	seen := make(map[protocol.EvidenceRef]struct{})
	for _, recipient := range recipients {
		for _, ref := range recipient.Evidence {
			seen[ref] = struct{}{}
		}
	}
	refs := make([]protocol.EvidenceRef, 0, len(seen))
	for ref := range seen {
		refs = append(refs, ref)
	}
	slices.Sort(refs)
	var result protocol.SupportAssemblyResult
	for _, ref := range refs {
		support, exists := s.support[ref]
		if !exists {
			return protocol.SupportAssemblyResult{}, fmt.Errorf("unknown evidence reference in support assembly")
		}
		result.Shared = append(result.Shared, protocol.EvidenceSupport{Evidence: ref, Support: support})
	}
	return result, nil
}

func (s *supportAssembly) Close() { s.support, s.closed = nil, true }
