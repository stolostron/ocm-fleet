// Package statefixture exercises the common profile contracts with real
// direct-key signatures and an RFC 6962 introduction stream. It is test support,
// not a continuity implementation: continuity's principal histories and sparse
// map belong to the subsequent profile implementation.
package statefixture

import (
	"encoding/json"
	"fmt"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/internal/merklelog"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

const (
	ProvenanceType   protocol.ProvenanceType = "test-streamed-key/v1"
	checkpointFormat protocol.MediaType      = "application/vnd.example.stream-checkpoint.v1+json"
	proofFormat      protocol.MediaType      = "application/vnd.example.stream-append.v1+json"
	supportFormat    protocol.MediaType      = "application/vnd.example.stream-membership.v1+json"
)

// NativeCheckpoint is decoded only by the profile. Common dispatch transports
// it without knowing that this test mechanism uses an RFC 6962 stream.
type NativeCheckpoint struct {
	Log  protocol.LogDomainID `json:"log"`
	Head protocol.Checkpoint  `json:"head"`
}

// Evidence adapts a real direct-key producer's outer type. Signature material
// and signed principal/assertion bytes remain exactly those of direct-key/v1.
func Evidence(evidence protocol.TypedEvidence) protocol.TypedEvidence {
	evidence.Encoded = evidence.Encoded.Clone()
	evidence.ProvenanceType = ProvenanceType
	return evidence
}

func DecodeCheckpoint(checkpoint protocol.ProfileCheckpoint) (NativeCheckpoint, error) {
	if err := checkpoint.Validate(); err != nil {
		return NativeCheckpoint{}, err
	}
	if checkpoint.ProvenanceType() != ProvenanceType || checkpoint.Format() != checkpointFormat {
		return NativeCheckpoint{}, fmt.Errorf("unexpected native checkpoint envelope")
	}
	var native NativeCheckpoint
	if err := json.Unmarshal(checkpoint.Payload(), &native); err != nil {
		return NativeCheckpoint{}, err
	}
	if err := native.Log.Validate(); err != nil {
		return NativeCheckpoint{}, err
	}
	if native.Log.Tenant != checkpoint.Scope().Source {
		return NativeCheckpoint{}, fmt.Errorf("native checkpoint changed its source")
	}
	if err := protocol.VerifyEvidenceLogUpdate(protocol.EmptyCheckpoint(), protocol.EvidenceLogUpdate{Checkpoint: native.Head}); err != nil {
		return NativeCheckpoint{}, err
	}
	return native, nil
}

type introduction struct {
	Evidence  protocol.EvidenceRef `json:"evidence"`
	Position  protocol.LogPosition `json:"position"`
	LeafHash  protocol.Digest      `json:"leaf_hash"`
	Principal protocol.Principal   `json:"principal"`
}

type introductionProof struct {
	Record      introduction      `json:"record"`
	Index       uint64            `json:"index"`
	Inclusion   []protocol.Digest `json:"inclusion"`
	Consistency []protocol.Digest `json:"consistency,omitempty"`
}

type membership struct {
	Head  protocol.Checkpoint `json:"head"`
	Proof introductionProof   `json:"proof"`
}

func asDirect(evidence protocol.TypedEvidence) (protocol.TypedEvidence, error) {
	if evidence.ProvenanceType != ProvenanceType {
		return protocol.TypedEvidence{}, protocol.ErrUnknownProvenanceType
	}
	evidence.ProvenanceType = protocol.ProvenanceTypeDirectKeyV1
	return evidence, nil
}

func parseHints(evidence protocol.TypedEvidence) (protocol.TentativeHints, error) {
	direct, err := asDirect(evidence)
	if err != nil {
		return protocol.TentativeHints{}, err
	}
	return directkey.ParseHints(direct)
}

func checkpoint(domain protocol.LogDomainID, scope protocol.ProfileStateScope, head protocol.Checkpoint) (protocol.ProfileCheckpoint, error) {
	encoded, err := protocol.MarshalCanonical(NativeCheckpoint{Log: domain, Head: head})
	if err != nil {
		return protocol.ProfileCheckpoint{}, err
	}
	return protocol.NewProfileCheckpoint(ProvenanceType, scope, checkpointFormat, encoded)
}

func treeCheckpoint(tree *merklelog.Tree, size uint64) (protocol.Checkpoint, error) {
	root, err := tree.RootAt(size)
	if err != nil {
		return protocol.Checkpoint{}, err
	}
	return protocol.NewCheckpoint(size, root)
}

func recordEvidence(record introduction) (protocol.TypedEvidence, error) {
	encoded, err := protocol.MarshalCanonical(record)
	return protocol.TypedEvidence{ProvenanceType: "test-stream-introduction/v1", Encoded: protocol.Encoded{MediaType: proofFormat, Bytes: encoded}}, err
}

func encodedProof(hashes [][]byte) ([]protocol.Digest, error) {
	encoded := make([]protocol.Digest, len(hashes))
	for i, hash := range hashes {
		value, err := protocol.EncodeDigest(hash)
		if err != nil {
			return nil, err
		}
		encoded[i] = value
	}
	return encoded, nil
}

func verifyIntroduction(head protocol.Checkpoint, proof introductionProof) error {
	evidence, err := recordEvidence(proof.Record)
	if err != nil {
		return err
	}
	return protocol.VerifyEvidenceLogInclusion(head, evidence, protocol.EvidenceLogInclusion{Index: proof.Index, InclusionProof: proof.Inclusion})
}
