package domainconstruct

import (
	"go/types"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
)

func TestCollectionBudgetPreservesUnwrittenMake(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want bool
	}{
		{"unwritten", "values := make([]ID, 1)", true},
		{"empty", "values := make([]ID, 0)", false},
		{"literal", "values := []ID{valid}", false},
		{"written", "values := make([]ID, 1); values[0] = valid", false},
		{"copied", "values := make([]ID, 1); copy(values, []ID{valid})", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			fn := buildFlowFunction(t, "package flow\ntype ID string\nfunc run(valid ID, mark func()) []ID {\n"+
				test.body+"\nmark()\nreturn values\n}")
			c := newFlowChecker(fn)
			object := fn.Pkg.Pkg.Scope().Lookup("ID").(*types.TypeName)
			c.policies = policySet{object: {name: "flow.ID", typ: object.Type(), fact: &constructionFact{Constructors: []string{"NewID"}}}}
			block := fn.Blocks[0]
			ret := block.Instrs[len(block.Instrs)-1].(*ssa.Return)
			point := instructionPoint(ret)
			view, known := c.collectionOf(ret.Results[0])
			if !known {
				t.Fatal("missing collection view")
			}
			context := c.contextAt(block)
			work := workBudget(1)
			c.work = &work
			problem := c.collectionAtProblem(view, point, point, context, make(map[valueVisit]bool), nil, make(map[collectionVisit]bool))
			if (problem != nil) != test.want || problem != nil && !problem.possible {
				t.Errorf("problem at work limit = %+v, want possible diagnostic %t", problem, test.want)
			}
		})
	}
}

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

func TestAppendBackingClassification(t *testing.T) {
	source := collectionView{end: 1}
	for _, test := range []struct {
		capacity capacityBounds
		want     appendBacking
	}{
		{exactCapacity(2), appendReuses},
		{exactCapacity(1), appendAllocates},
		{capacityBounds{1, 2}, appendMayAllocate},
	} {
		base := collectionView{end: 1, capacity: test.capacity}
		if got := appendToBacking(base, source).backing; got != test.want {
			t.Errorf("backing for capacity %+v = %v, want %v", test.capacity, got, test.want)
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

func TestCopyCoverageFromRepeatedFieldReads(t *testing.T) {
	function := buildFlowFunction(t, `package flow
type Record struct{ Values []string }
func run(record Record) []string {
  values := make([]string, len(record.Values))
  copy(values, record.Values)
  return values
}`)
	c := newFlowChecker(function)
	for _, instruction := range function.Blocks[0].Instrs {
		call, ok := instruction.(*ssa.Call)
		if !ok {
			continue
		}
		if builtin, ok := call.Call.Value.(*ssa.Builtin); !ok || builtin.Name() != "copy" {
			continue
		}
		destination, dstKnown := c.collectionOf(call.Call.Args[0])
		source, srcKnown := c.collectionOf(call.Call.Args[1])
		if !dstKnown || !srcKnown || !copyCoversView(destination, source, destination) {
			var instructions strings.Builder
			_, _ = function.WriteTo(&instructions)
			t.Fatalf("copy did not cover its destination: destination=%+v (%v), source=%+v (%v)\n%s",
				destination, dstKnown, source, srcKnown, instructions.String())
		}
		return
	}
	t.Fatal("fixture lost its copy")
}
