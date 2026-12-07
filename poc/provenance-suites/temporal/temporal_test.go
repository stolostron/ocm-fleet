package temporal

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/internal/merklelog"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
	"github.com/transparency-dev/merkle/rfc6962"
)

func TestPrepareLogsWithoutUpdatesRetainsState(t *testing.T) {
	domain := temporalTestLogDomain()
	retained := map[protocol.LogDomainID]protocol.Checkpoint{domain: newLogFixture(t).u2.Checkpoint}
	prepared, err := PrepareLogs(retained, nil, continuityTestTrust())
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(prepared.NextState, retained) {
		t.Fatal("absent log material changed temporal state")
	}
	if _, err := prepared.Log.VerifyOccurrence(context.Background(), testLogEvidence("one"), protocol.EvidenceLogInclusion{Domain: domain}); !errors.Is(err, protocol.ErrInvalidLogInclusion) {
		t.Fatalf("inclusion without a prepared checkpoint: %v", err)
	}
}

func TestPrepareLogsRequiresExactRetainedPrefix(t *testing.T) {
	fx := newLogFixture(t)
	domain := temporalTestLogDomain()
	forkRoot := mustForkRoot(t)
	fromEmpty := mustEvidenceLogUpdate(t, fx.tree, protocol.EmptyCheckpoint())
	// RFC 6962 alone permits this equal-size no-op; the protocol also requires
	// the proof's explicit From to equal the retained checkpoint.
	if err := protocol.VerifyEvidenceLogUpdate(fx.u2.Checkpoint, fromEmpty); err != nil {
		t.Fatal(err)
	}
	tampered := fx.u2
	tampered.ConsistencyProof = append([]protocol.Digest(nil), fx.u2.ConsistencyProof...)
	tampered.ConsistencyProof[0] = forkRoot
	for _, tc := range []struct {
		name     string
		retained protocol.Checkpoint
		update   protocol.EvidenceLogUpdate
		wantErr  error
	}{
		{"normal extension", protocol.EmptyCheckpoint(), fx.u1, nil},
		{"equal-head retry", fx.u2.Checkpoint, mustEvidenceLogUpdate(t, fx.tree, fx.u2.Checkpoint), nil},
		{"older From with equal successor", fx.u2.Checkpoint, fromEmpty, protocol.ErrStaleState},
		{"older From with lagging successor", fx.u2.Checkpoint, protocol.EvidenceLogUpdate{Domain: domain, From: fx.u1.Checkpoint, Checkpoint: protocol.EmptyCheckpoint()}, protocol.ErrStaleState},
		{"older From with forked successor", fx.u2.Checkpoint, protocol.EvidenceLogUpdate{Domain: domain, From: fx.u1.Checkpoint, Checkpoint: protocol.Checkpoint{Size: fx.u2.Checkpoint.Size, Root: forkRoot}}, protocol.ErrStaleState},
		{"same-size different From root", fx.u2.Checkpoint, protocol.EvidenceLogUpdate{Domain: domain, From: protocol.Checkpoint{Size: fx.u2.Checkpoint.Size, Root: forkRoot}, Checkpoint: fx.u2.Checkpoint}, protocol.ErrInvalidLogUpdate},
		{"newer From", fx.u1.Checkpoint, protocol.EvidenceLogUpdate{Domain: domain, From: fx.u2.Checkpoint, Checkpoint: fx.u2.Checkpoint}, protocol.ErrInvalidLogUpdate},
		{"rollback successor", fx.u2.Checkpoint, protocol.EvidenceLogUpdate{Domain: domain, From: fx.u2.Checkpoint, Checkpoint: fx.u1.Checkpoint}, protocol.ErrInvalidLogUpdate},
		{"skip-ahead", fx.u1.Checkpoint, protocol.EvidenceLogUpdate{Domain: domain, From: fx.u1.Checkpoint, Checkpoint: protocol.Checkpoint{Size: 99, Root: forkRoot}}, protocol.ErrInvalidLogUpdate},
		{"bad consistency", fx.u1.Checkpoint, tampered, protocol.ErrInvalidLogUpdate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retained := map[protocol.LogDomainID]protocol.Checkpoint{domain: tc.retained}
			prepared, err := PrepareLogs(retained, []protocol.EvidenceLogUpdate{tc.update}, continuityTestTrust())
			if tc.wantErr == nil {
				if err != nil {
					t.Fatal(err)
				}
				if prepared.NextState[domain] != tc.update.Checkpoint {
					t.Fatalf("successor = %+v", prepared.NextState[domain])
				}
			} else {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("error = %v, want %v", err, tc.wantErr)
				}
				other := protocol.ErrStaleState
				if tc.wantErr == other {
					other = protocol.ErrInvalidLogUpdate
				}
				if errors.Is(err, other) {
					t.Fatalf("ambiguous failure classification: %v", err)
				}
				if prepared.Log != nil || len(prepared.NextState) != 0 {
					t.Fatal("failed preparation returned installable state")
				}
			}
			if retained[domain] != tc.retained {
				t.Fatal("preparation mutated retained input")
			}
		})
	}
}

func TestPreparedConsistencySurvivesLaterOccurrenceFailure(t *testing.T) {
	fx := newLogFixture(t)
	prepared := mustPrepareLogs(t, protocol.EmptyCheckpoint(), fx.u1)
	// Consistency is retained independently of root authentication or semantics.
	if _, err := prepared.Log.VerifyOccurrence(context.Background(), fx.e2, fx.i1); !errors.Is(err, protocol.ErrInvalidLogInclusion) {
		t.Fatalf("mismatched evidence: %v", err)
	}
	if prepared.NextState[temporalTestLogDomain()] != fx.u1.Checkpoint {
		t.Fatal("item rejection rolled back independently verified consistency")
	}
}

func TestVerifyOccurrence(t *testing.T) {
	fx := newLogFixture(t)
	ctx := context.Background()
	i1AtHead := mustEvidenceLogInclusion(t, fx.tree, fx.i1.Index)

	t.Run("valid pair returns domain identity and index", func(t *testing.T) {
		prepared := mustPrepareLogs(t, fx.u1.Checkpoint, fx.u2)
		got, err := prepared.Log.VerifyOccurrence(ctx, fx.e1, i1AtHead)
		if err != nil {
			t.Fatalf("VerifyOccurrence: %v", err)
		}
		want := protocol.VerifiedEvidenceLogBinding{
			Position: protocol.LogPosition{
				Domain: temporalTestLogDomain(),
				Index:  fx.i1.Index,
			},
			Evidence: mustIdentity(t, fx.e1),
		}
		if got != want {
			t.Fatalf("binding = %+v, want %+v", got, want)
		}
	})

	t.Run("moved inclusion onto other evidence fails", func(t *testing.T) {
		prepared := mustPrepareLogs(t, fx.u1.Checkpoint, fx.u2)
		_, err := prepared.Log.VerifyOccurrence(ctx, fx.e1, fx.i2)
		if !errors.Is(err, protocol.ErrInvalidLogInclusion) {
			t.Fatalf("error = %v, want ErrInvalidLogInclusion", err)
		}
	})

	t.Run("second call with the same pair returns the cached binding", func(t *testing.T) {
		prepared := mustPrepareLogs(t, fx.u1.Checkpoint, fx.u2)
		first, err := prepared.Log.VerifyOccurrence(ctx, fx.e1, i1AtHead)
		if err != nil {
			t.Fatalf("first VerifyOccurrence: %v", err)
		}
		second, err := prepared.Log.VerifyOccurrence(ctx, fx.e1, i1AtHead)
		if err != nil {
			t.Fatalf("second VerifyOccurrence: %v", err)
		}
		if first != second {
			t.Fatalf("cached binding = %+v, want %+v", second, first)
		}
	})
}

func TestVerifyOccurrenceRejectsSecondOccurrenceOfSameIdentity(t *testing.T) {
	evidence := testLogEvidence("same-payload")
	tree := merklelog.New()
	leafHash := mustLeafHash(t, evidence)
	if _, _, err := tree.AppendHash(leafHash); err != nil {
		t.Fatalf("append index 0: %v", err)
	}
	if _, _, err := tree.AppendHash(leafHash); err != nil {
		t.Fatalf("append index 1: %v", err)
	}
	checkpoint := mustCheckpoint(t, tree, tree.Size())
	first := mustEvidenceLogInclusion(t, tree, 0)
	second := mustEvidenceLogInclusion(t, tree, 1)
	if err := protocol.VerifyEvidenceLogInclusion(checkpoint, evidence, first); err != nil {
		t.Fatalf("Merkle inclusion at index 0: %v", err)
	}
	if err := protocol.VerifyEvidenceLogInclusion(checkpoint, evidence, second); err != nil {
		t.Fatalf("Merkle inclusion at index 1: %v", err)
	}

	update := mustEvidenceLogUpdate(t, tree, protocol.EmptyCheckpoint())
	prepared := mustPrepareLogs(t, protocol.EmptyCheckpoint(), update)
	if _, err := prepared.Log.VerifyOccurrence(context.Background(), evidence, first); err != nil {
		t.Fatal(err)
	}
	_, err := prepared.Log.VerifyOccurrence(context.Background(), evidence, second)
	if !errors.Is(err, ErrSecondOccurrence) {
		t.Fatalf("error = %v, want ErrSecondOccurrence", err)
	}
}

func TestVerifyOccurrenceMemoizesFirstBinding(t *testing.T) {
	fx := newLogFixture(t)
	prepared := mustPrepareLogs(t, protocol.EmptyCheckpoint(), fx.u1)
	ctx := context.Background()

	got, err := prepared.Log.VerifyOccurrence(ctx, fx.e1, fx.i1)
	if err != nil {
		t.Fatalf("memo hit: %v", err)
	}
	want := protocol.VerifiedEvidenceLogBinding{
		Position: protocol.LogPosition{
			Domain: temporalTestLogDomain(),
			Index:  fx.i1.Index,
		},
		Evidence: mustIdentity(t, fx.e1),
	}
	if got != want {
		t.Fatalf("root binding = %+v, want %+v", got, want)
	}

	other := fx.i1
	other.Index = fx.i1.Index + 1
	_, err = prepared.Log.VerifyOccurrence(ctx, fx.e1, other)
	if !errors.Is(err, ErrSecondOccurrence) {
		t.Fatalf("conflicting root pair error = %v, want ErrSecondOccurrence", err)
	}
}

func TestVerifyOccurrenceDoesNotMemoizeFailure(t *testing.T) {
	fx := newLogFixture(t)
	prepared := mustPrepareLogs(t, fx.u1.Checkpoint, fx.u2)
	ctx := context.Background()
	if _, err := prepared.Log.VerifyOccurrence(ctx, fx.e1, fx.i2); !errors.Is(err, protocol.ErrInvalidLogInclusion) {
		t.Fatalf("mismatched pair error = %v, want ErrInvalidLogInclusion", err)
	}
	i1AtHead := mustEvidenceLogInclusion(t, fx.tree, fx.i1.Index)
	if _, err := prepared.Log.VerifyOccurrence(ctx, fx.e1, i1AtHead); err != nil {
		t.Fatalf("valid pair after failure: %v", err)
	}
}

type logFixture struct {
	tree   *merklelog.Tree
	e1, e2 protocol.TypedEvidence
	u1, u2 protocol.EvidenceLogUpdate
	i1, i2 protocol.EvidenceLogInclusion
}

func newLogFixture(t *testing.T) logFixture {
	t.Helper()
	tree := merklelog.New()
	e1 := testLogEvidence("one")
	u1, i1 := mustAppendLog(t, tree, protocol.EmptyCheckpoint(), e1)
	e2 := testLogEvidence("two")
	u2, i2 := mustAppendLog(t, tree, u1.Checkpoint, e2)
	return logFixture{tree: tree, e1: e1, e2: e2, u1: u1, u2: u2, i1: i1, i2: i2}
}

func mustPrepareLogs(t *testing.T, retained protocol.Checkpoint, update protocol.EvidenceLogUpdate) PreparedLogs {
	t.Helper()
	prepared, err := PrepareLogs(map[protocol.LogDomainID]protocol.Checkpoint{update.Domain: retained}, []protocol.EvidenceLogUpdate{update}, continuityTestTrust())
	if err != nil {
		t.Fatalf("PrepareLogs: %v", err)
	}
	return prepared
}

func testLogEvidence(label string) protocol.TypedEvidence {
	return protocol.TypedEvidence{
		ProvenanceType: protocol.ProvenanceTypeDirectKeyV1,
		Encoded: protocol.Encoded{
			MediaType: "application/test+json",
			Bytes:     []byte(label),
		},
	}
}

func mustIdentity(t *testing.T, evidence protocol.TypedEvidence) protocol.Digest {
	t.Helper()
	identity, err := evidence.Identity()
	if err != nil {
		t.Fatalf("evidence identity: %v", err)
	}
	return identity
}

func mustLeafHash(t *testing.T, evidence protocol.TypedEvidence) []byte {
	t.Helper()
	leafHash, err := protocol.LeafHash(mustIdentity(t, evidence))
	if err != nil {
		t.Fatalf("leaf hash: %v", err)
	}
	return leafHash
}

func mustForkRoot(t *testing.T) protocol.Digest {
	t.Helper()
	root, err := protocol.EncodeDigest(bytes.Repeat([]byte{0xff}, rfc6962.DefaultHasher.Size()))
	if err != nil {
		t.Fatalf("encode fork root: %v", err)
	}
	return root
}

func mustCheckpoint(t *testing.T, tree *merklelog.Tree, size uint64) protocol.Checkpoint {
	t.Helper()
	root, err := tree.RootAt(size)
	if err != nil {
		t.Fatalf("root at %d: %v", size, err)
	}
	checkpoint, err := protocol.NewCheckpoint(size, root)
	if err != nil {
		t.Fatalf("checkpoint at %d: %v", size, err)
	}
	return checkpoint
}

func mustEvidenceLogUpdate(t *testing.T, tree *merklelog.Tree, from protocol.Checkpoint) protocol.EvidenceLogUpdate {
	t.Helper()
	current := mustCheckpoint(t, tree, tree.Size())
	consistency, err := tree.ConsistencyProof(from.Size, current.Size)
	if err != nil {
		t.Fatalf("consistency proof: %v", err)
	}
	return protocol.EvidenceLogUpdate{
		Domain:           temporalTestLogDomain(),
		From:             from,
		Checkpoint:       current,
		ConsistencyProof: protocol.EncodeProof(consistency),
	}
}

func mustEvidenceLogInclusion(t *testing.T, tree *merklelog.Tree, index uint64) protocol.EvidenceLogInclusion {
	t.Helper()
	inclusion, err := tree.InclusionProof(index, tree.Size())
	if err != nil {
		t.Fatalf("inclusion proof: %v", err)
	}
	return protocol.EvidenceLogInclusion{
		Domain:         temporalTestLogDomain(),
		Index:          index,
		InclusionProof: protocol.EncodeProof(inclusion),
	}
}

func mustAppendLog(t *testing.T, tree *merklelog.Tree, from protocol.Checkpoint, evidence protocol.TypedEvidence) (protocol.EvidenceLogUpdate, protocol.EvidenceLogInclusion) {
	t.Helper()
	if _, _, err := tree.AppendHash(mustLeafHash(t, evidence)); err != nil {
		t.Fatalf("append leaf: %v", err)
	}
	return mustEvidenceLogUpdate(t, tree, from), mustEvidenceLogInclusion(t, tree, tree.Size()-1)
}

func profileDigest(profile protocol.ProfileConfig) protocol.Digest {
	reference, err := profile.Digest()
	if err != nil {
		panic(err)
	}
	return reference
}

func temporalTestLogDomain() protocol.LogDomainID {
	return protocol.TenantEvidenceLog(protocol.Tenant{PrincipalAuthority: protocol.PrincipalAuthority{Scheme: protocol.IdentitySchemeOIDCSubV1, Authority: continuityTestAuthority}})
}
