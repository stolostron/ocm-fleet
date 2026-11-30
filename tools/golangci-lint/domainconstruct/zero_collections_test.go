package domainconstruct

import (
	"slices"
	"testing"
)

// Enumerate concrete executions of each abstract append, including those
// whose source length or backing capacity has no known upper bound.
func TestAppendWritesOnOriginalBacking(t *testing.T) {
	var sources []collectionView
	for shortest := int64(0); shortest <= 3; shortest++ {
		for _, longest := range []int64{shortest, 4, -1} {
			var source collectionView
			source.setLengthBounds(shortest, longest)
			sources = append(sources, source)
		}
	}
	for low := int64(0); low <= 2; low++ {
		for high := low; high <= 3; high++ {
			for minCap := high; minCap <= 4; minCap++ {
				for _, maxCap := range []int64{minCap, 5, -1} {
					base := collectionView{start: low, end: high, capacity: capacityBounds{minCap, maxCap}}
					for _, source := range sources {
						checkAppendExecutions(t, base, source)
					}
				}
			}
		}
	}
}

func checkAppendExecutions(t *testing.T, base, source collectionView) {
	t.Helper()
	effect := appendToBacking(base, source)
	for capacity := base.capacity.min; capacity <= 6 && (base.capacity.max < 0 || capacity <= base.capacity.max); capacity++ {
		for count := source.guaranteedSize(); count <= 6 && (source.size() < 0 || count <= source.size()); count++ {
			original := make([]int, capacity)
			added := slices.Repeat([]int{1}, int(count))
			result := append(original[base.start:base.end], added...)
			for index, value := range original {
				slot := int64(index)
				possible := slot >= effect.writes.start && (effect.writes.end < 0 || slot < effect.writes.end)
				guaranteed := slot >= effect.writes.start && slot < effect.writes.guaranteedEnd()
				if value != 0 && !possible || guaranteed && value == 0 {
					t.Fatalf("append [%d:%d] cap %d + %d wrote %d at %d, predicted %+v", base.start, base.end, capacity, count, value, slot, effect.writes)
				}
			}
			if len(result) > 0 && base.start < capacity {
				reused := &result[0] == &original[base.start]
				if effect.backing == appendReuses && !reused || effect.backing == appendAllocates && reused {
					t.Fatalf("append [%d:%d] cap %d + %d: reuse %v, predicted %v", base.start, base.end, capacity, count, reused, effect.backing)
				}
			}
		}
	}
}
