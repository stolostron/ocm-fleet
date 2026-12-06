package domainconstruct

import (
	"go/ast"
	"testing"
)

func TestSliceViewCutoffPreservesOnlyVisibleEvidence(t *testing.T) {
	c := &checker{}
	owner := ownership{policy: &policy{}}
	makeViews := func(count int, evidence ownership) *repackedSlice {
		views := make([]storageSliceView, count)
		for index := range views {
			views[index].storageSliceSpan = storageSliceSpan{origin: &ast.CompositeLit{}, end: 1, limit: 1}
			if evidence.policy != nil {
				views[index].slots = []sliceSlotRange{{start: 0, end: 1, binding: sliceSlotBinding{owner: evidence}}}
			}
		}
		return &repackedSlice{views: views}
	}
	known := makeViews(maxLocalSliceViews, owner)
	clean := makeViews(maxLocalSliceViews, ownership{})
	if got := c.repackedAccessOwner(c.joinSliceViews(known, clean, nil), nil, nil); got.policy != owner.policy || !got.possible {
		t.Errorf("untracked alternative left certainty at %+v", got)
	}
	if got := c.repackedAccessOwner(c.joinSliceViews(clean, known, nil), nil, nil); got.policy != nil {
		t.Errorf("cutoff supplied ownership evidence %+v", got)
	}
}
