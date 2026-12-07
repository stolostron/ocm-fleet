package temporal

import (
	"context"
	"testing"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/internal/merklelog"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

func TestNamedLogsRetainIndependentPrefixesAndRejectCrossLogSubstitution(t *testing.T) {
	trust := continuityTestTrust()
	provider := protocol.Tenant{PrincipalAuthority: trust.AuthorityRegistry[0].PrincipalAuthority, Partition: "provider"}
	consumer := provider
	consumer.Partition = "consumer"
	var updates []protocol.EvidenceLogUpdate
	var inclusions []protocol.EvidenceLogInclusion
	evidence := continuityTestEvidence("X")
	for _, tenant := range []protocol.Tenant{provider, consumer} {
		tree := merklelog.New()
		update, inclusion := mustAppendLog(t, tree, protocol.EmptyCheckpoint(), evidence)
		update.Domain = protocol.TenantEvidenceLog(tenant)
		inclusion.Domain = update.Domain
		updates = append(updates, update)
		inclusions = append(inclusions, inclusion)
	}
	prepared, err := PrepareLogs(nil, updates, trust)
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.NextState) != 2 {
		t.Fatalf("retained %d log instances, want 2", len(prepared.NextState))
	}
	for i, inclusion := range inclusions {
		binding, err := prepared.Log.VerifyOccurrence(context.Background(), evidence, inclusion)
		if err != nil || binding.Position.Domain != updates[i].Domain {
			t.Fatalf("occurrence %d = %+v, %v", i, binding, err)
		}
	}
	forged := updates[0]
	forged.Domain.Instance = "courier-invented"
	if _, err := PrepareLogs(nil, []protocol.EvidenceLogUpdate{forged}, trust); err == nil {
		t.Fatal("courier selected an unauthenticated log instance")
	}
	if _, err := PrepareLogs(nil, []protocol.EvidenceLogUpdate{updates[0], updates[0]}, trust); err == nil {
		t.Fatal("accepted duplicate log updates")
	}
}
