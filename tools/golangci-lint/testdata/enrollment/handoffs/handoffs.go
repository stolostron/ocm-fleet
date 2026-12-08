package domain

import (
	"slices"

	pb "github.com/stolostron/ocm-fleet/server/gen/ocm/v1alpha"
)

// These methods run against a trial-enrolled Delivery in a copy of the server.
func (d *Delivery) sharedProto() []*pb.Manifest {
	var rows []*pb.Manifest
	rows = append(rows, &pb.Manifest{Raw: d.manifests[0].Raw})
	return rows // want domainconstruct.mutable-exposure known return
}

func (d *Delivery) detachedProto() []*pb.Manifest {
	var rows []*pb.Manifest
	rows = append(rows, &pb.Manifest{Raw: slices.Clone(d.manifests[0].Raw)})
	return rows
}

func (d *Delivery) sharedRows() []Manifest {
	out := append([]Manifest(nil), d.manifests...)
	return out // want domainconstruct.mutable-exposure possible return
}

func (d *Delivery) detachedRows() []Manifest {
	out := append([]Manifest(nil), d.manifests...)
	for i := range out {
		out[i].Raw = slices.Clone(out[i].Raw)
	}
	return out
}

func (d *Delivery) appendToCaller(dst []Manifest) {
	_ = append(dst[:0:1], d.manifests[0]) // want domainconstruct.mutable-exposure known append
}

func (d *Delivery) appendToPossibleCaller(dst []Manifest) {
	_ = append(dst[:0], d.manifests[0]) // want domainconstruct.mutable-exposure possible append
}

func (d *Delivery) appendToFresh(dst []Manifest) {
	_ = append(dst[:0:0], d.manifests[0])
}

func (d *Delivery) appendRawWithRoom() int {
	raw := d.manifests[0].Raw[:1:2]
	return len(append(raw, '!')) // want domainconstruct.field-write known assignment
}

func (d *Delivery) appendRawWithUnknownRoom() int {
	raw := d.manifests[0].Raw
	return len(append(raw, '!')) // want domainconstruct.field-write possible assignment
}

func (d *Delivery) appendCappedRaw() []byte {
	raw := d.manifests[0].Raw[:1:1]
	return append(raw, '!')
}
