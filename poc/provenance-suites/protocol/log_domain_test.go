package protocol

import (
	"errors"
	"strings"
	"testing"
)

func TestTrustConfigurationRejectsUnusableStateNamespaces(t *testing.T) {
	for _, oversizedLog := range []bool{false, true} {
		trust, _ := selectionFixture(t)
		if oversizedLog {
			trust.AuthorityRegistry[0].EvidenceLogInstance = strings.Repeat("x", 4097)
		} else {
			trust.AuthorityRegistry[0].ProvenanceProfiles[0].StateLineage = strings.Repeat("x", 257)
		}
		trust.AuthorityRegistry[0].DeliveryPolicies[0].Profiles = []Digest{profileDigest(trust.AuthorityRegistry[0].ProvenanceProfiles[0])}
		if err := trust.Validate(); !errors.Is(err, ErrInvalidTrustConfiguration) {
			t.Fatalf("unusable state namespace = %v", err)
		}
	}
}

func TestValidityNeverComparesDifferentTenantLogInstances(t *testing.T) {
	provider := Tenant{PrincipalAuthority: PrincipalAuthority{Scheme: IdentitySchemeOIDCSubV1, Authority: "https://issuer.example.test"}, Partition: "provider"}
	consumer := provider
	consumer.Partition = "consumer"
	providerLog := TenantEvidenceLog(provider)
	consumerLog := TenantEvidenceLog(consumer)
	otherInstance := providerLog
	otherInstance.Instance = "replacement"
	window := AuthenticatedValidityWindow{EstablishedBy: &AuthenticatedTemporalBoundary{Log: &AuthenticatedLogBoundary{Position: LogPosition{Domain: providerLog, Index: 3}}}}
	for _, other := range []LogDomainID{consumerLog, otherInstance} {
		if other == providerLog {
			t.Fatal("different source logs have the same identity")
		}
		if err := CheckTemporalValidity(VerifiedSubjectTemporalInfo{LogPosition: &LogPosition{Domain: other, Index: 4}}, window); !errors.Is(err, ErrTemporalValidity) {
			t.Fatalf("cross-log comparison error = %v, want temporal rejection", err)
		}
	}
	if err := CheckTemporalValidity(VerifiedSubjectTemporalInfo{LogPosition: &LogPosition{Domain: providerLog, Index: 4}}, window); err != nil {
		t.Fatalf("same-log comparison: %v", err)
	}
}

func TestEvidenceLogScopeComesFromAuthenticatedSourceConfiguration(t *testing.T) {
	tenant := Tenant{PrincipalAuthority: PrincipalAuthority{Scheme: IdentitySchemeOIDCSubV1, Authority: "https://issuer.example.test"}, Partition: "provider"}
	config := AuthorityConfig{PrincipalAuthority: tenant.PrincipalAuthority, EvidenceLogInstance: "retained-lineage"}
	log, err := config.EvidenceLog(tenant)
	if err != nil || log.Tenant != tenant || log.Instance != "retained-lineage" {
		t.Fatalf("configured log = %+v, %v", log, err)
	}
	tenant.Authority = "https://other.example.test"
	if _, err := config.EvidenceLog(tenant); err == nil {
		t.Fatal("accepted a tenant outside the configured principal authority")
	}
}

func testLogDomain() LogDomainID {
	return TenantEvidenceLog(Tenant{PrincipalAuthority: PrincipalAuthority{Scheme: IdentitySchemeOIDCSubV1, Authority: "https://issuer.example.test"}})
}
