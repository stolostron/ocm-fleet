package domain

import (
	"testing"
	"time"
)

func TestEnrolledHandoffs(t *testing.T) {
	newDelivery := func(raw []byte) Delivery {
		return NewDelivery("delivery", "fulfillment", "target", []Manifest{{Raw: raw}}, 1, time.Unix(0, 0))
	}
	for _, tc := range []struct {
		name   string
		raw    func(*Delivery) []byte
		shared bool
	}{
		{"shared DTO", func(d *Delivery) []byte { return d.sharedProto()[0].Raw }, true},
		{"detached DTO", func(d *Delivery) []byte { return d.detachedProto()[0].Raw }, false},
		{"shallow copy", func(d *Delivery) []byte { return d.sharedRows()[0].Raw }, true},
		{"deep copy", func(d *Delivery) []byte { return d.detachedRows()[0].Raw }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelivery([]byte("a"))
			tc.raw(&d)[0] = 'x'
			if shared := d.manifests[0].Raw[0] == 'x'; shared != tc.shared {
				t.Errorf("caller can change delivery = %v, want %v", shared, tc.shared)
			}
		})
	}
	empty := NewDelivery("delivery", "fulfillment", "target", nil, 1, time.Unix(0, 0))
	if cap(empty.sharedRows()) != 0 || cap(empty.detachedRows()) != 0 {
		t.Fatal("an empty source should expose no rows")
	}
	for _, tc := range []struct {
		name     string
		appendTo func(*Delivery, []Manifest)
		capacity int
		shared   bool
	}{
		{"caller", (*Delivery).appendToCaller, 1, true},
		{"possible reuse", (*Delivery).appendToPossibleCaller, 1, true},
		{"possible allocation", (*Delivery).appendToPossibleCaller, 0, false},
		{"forced allocation", (*Delivery).appendToFresh, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDelivery([]byte("a"))
			dst := make([]Manifest, tc.capacity)
			tc.appendTo(&d, dst)
			if len(dst) > 0 && dst[0].Raw != nil {
				dst[0].Raw[0] = 'x'
			}
			if shared := d.manifests[0].Raw[0] == 'x'; shared != tc.shared {
				t.Errorf("caller can change delivery = %v, want %v", shared, tc.shared)
			}
		})
	}
	for _, tc := range []struct {
		name       string
		appendByte func(*Delivery) int
		capacity   int
		writes     bool
	}{
		{"known write", (*Delivery).appendRawWithRoom, 2, true},
		{"unknown room reuses", (*Delivery).appendRawWithUnknownRoom, 2, true},
		{"unknown room allocates", (*Delivery).appendRawWithUnknownRoom, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backing := []byte("ab")
			d := newDelivery(backing[:1:tc.capacity])
			if tc.appendByte(&d) != 2 || (backing[1] == '!') != tc.writes {
				t.Errorf("backing after append = %q, want write = %v", backing, tc.writes)
			}
		})
	}
	t.Run("capped bytes", func(t *testing.T) {
		backing := []byte("ab")
		d := newDelivery(backing[:1])
		raw := d.appendCappedRaw()
		if string(raw) != "a!" {
			t.Fatalf("appended bytes = %q, want a!", raw)
		}
		raw[0] = 'x'
		if string(backing) != "ab" {
			t.Errorf("delivery backing = %q, want ab", backing)
		}
	})
}
