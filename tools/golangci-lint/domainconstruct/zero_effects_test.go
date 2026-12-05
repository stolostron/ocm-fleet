package domainconstruct

import (
	"fmt"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
)

func TestMutationReachabilityChargesStructDescent(t *testing.T) {
	shape := types.NewStruct([]*types.Var{types.NewField(token.NoPos, nil, "Field", types.Typ[types.String], false)}, nil)
	work := workBudget(1)
	c := &zeroChecker{work: &work}
	if !c.memoryMayReference(address{}, shape, mutationTarget{}, flowPoint{}, flowPoint{}, nil) {
		t.Fatal("descent past the work limit proved storage disjoint")
	}
	work = 3
	if c.memoryMayReference(address{}, shape, mutationTarget{}, flowPoint{}, flowPoint{}, nil) {
		t.Fatal("complete scalar field traversal retained a possible alias")
	}
}

func TestCollectionReachabilityChargesSkippedInstructions(t *testing.T) {
	function := buildFlowFunction(t, `package flow
func run(raw *string, use func([]string, int), count int) {
  var values [1]string
  use(values[:], count*2+1)
}`)
	for _, instruction := range function.Blocks[0].Instrs {
		call, ok := instruction.(*ssa.Call)
		if !ok || call.Call.Value != function.Params[1] {
			continue
		}
		c := newFlowChecker(function)
		view, known := c.collectionOf(call.Call.Args[0])
		if !known {
			t.Fatal("fixture lost the array backing")
		}
		storage := mutationTarget{address: address{root: function.Params[0]}}
		point := instructionPoint(call)
		work := workBudget(1)
		c.work = &work
		if !c.collectionMayReference(view, storage, point, make(map[ssa.Value]bool)) {
			t.Fatal("a scan past the work limit proved disjointness")
		}
		c.resetWork()
		if c.collectionMayReference(view, storage, point, make(map[ssa.Value]bool)) {
			t.Fatal("the completed scan found a reference in an uninitialized array")
		}
		return
	}
	t.Fatal("fixture lost its call")
}

func TestMutationReachabilityAcrossJoins(t *testing.T) {
	c, raw, invoke := mutationAcrossJoins(t)
	if kind := c.callMutation(&invoke.Call, address{root: raw}, instructionPoint(invoke)); kind != mutationReadOnly {
		t.Errorf("invocation of unrelated destinations has mutation kind %v", kind)
	}
}

func TestRepeatedMutationReachabilityAllocations(t *testing.T) {
	c, raw, invoke := mutationAcrossJoins(t)
	point := instructionPoint(invoke)
	allocations := testing.AllocsPerRun(3, func() {
		if kind := c.callMutation(&invoke.Call, address{root: raw}, point); kind != mutationReadOnly {
			t.Fatalf("invocation of unrelated destinations has mutation kind %v", kind)
		}
	})
	if allocations > 5 {
		t.Errorf("repeated reachability query allocates %.0f times", allocations)
	}
}

func TestMutationTargetsStayIndependent(t *testing.T) {
	function := buildFlowFunction(t, `package flow
type Record struct { First, Second string }
func inspect(record *Record, elements *[2]string) { _, _ = record.First, elements[0] }
func run(mutate func(...any)) {
  var record Record
  var elements [2]string
  inspect(&record, &elements)
  mutate(&record.First)
  mutate(&elements[0])
}`)
	var record, elements *ssa.Alloc
	var calls []*ssa.Call
	for _, block := range function.Blocks {
		for _, instruction := range block.Instrs {
			if allocation, ok := instruction.(*ssa.Alloc); ok {
				switch allocation.Comment {
				case "record":
					record = allocation
				case "elements":
					elements = allocation
				}
			}
			if call, ok := instruction.(*ssa.Call); ok && call.Call.Value == function.Params[0] {
				calls = append(calls, call)
			}
		}
	}
	if record == nil || elements == nil || len(calls) != 2 {
		t.Fatal("fixture lost its storage or mutations")
	}
	c := newFlowChecker(function)
	for _, index := range []int{0, 1, 0} {
		want := mutationReadOnly
		if index == 0 {
			want = mutationUnknown
		}
		if got := c.callMutation(&calls[0].Call, address{root: record, path: []int{index}}, instructionPoint(calls[0])); got != want {
			t.Errorf("field %d mutation=%v, want %v", index, got, want)
		}
	}
	for _, span := range []elementRange{{0, 1}, {0, 2}, {0, 1}, {1, 2}} {
		want := mutationReadOnly
		if span.start == 0 {
			want = mutationUnknown
		}
		view := collectionView{storage: address{root: elements}, start: span.start, end: span.end}
		if got := c.collectionMutation(&calls[1].Call, view, instructionPoint(calls[1])); got != want {
			t.Errorf("range %+v mutation=%v, want %v", span, got, want)
		}
	}
}

func BenchmarkMutationReachabilityAcrossJoins(b *testing.B) {
	c, raw, invoke := mutationAcrossJoins(b)
	point := instructionPoint(invoke)
	b.ReportAllocs()
	for b.Loop() {
		if kind := c.callMutation(&invoke.Call, address{root: raw}, point); kind != mutationReadOnly {
			b.Fatalf("invocation of unrelated destinations has mutation kind %v", kind)
		}
	}
}

func mutationAcrossJoins(t testing.TB) (*zeroChecker, *ssa.Alloc, *ssa.Call) {
	t.Helper()
	var source strings.Builder
	source.WriteString(`package flow
func inspect(raw *string) { _ = *raw }
func run(invoke func(...any), mark func(int), flags []bool) {
  var raw, other string
  inspect(&raw)
  destinations := []any{&other}
`)
	// Side effects preserve the joins in SSA. A path-by-path traversal would
	// inspect billions of paths even though each block has the same storage.
	for index := range 32 {
		fmt.Fprintf(&source, "if flags[%d] { mark(1) } else { mark(2) }\n", index)
	}
	source.WriteString("invoke(destinations...)\n}")
	function := buildFlowFunction(t, source.String())
	var raw *ssa.Alloc
	var invoke *ssa.Call
	for _, block := range function.Blocks {
		for _, instruction := range block.Instrs {
			if allocation, ok := instruction.(*ssa.Alloc); ok && allocation.Comment == "raw" {
				raw = allocation
			}
			if call, ok := instruction.(*ssa.Call); ok && call.Call.Value.Name() == "invoke" {
				invoke = call
			}
		}
	}
	if raw == nil || invoke == nil {
		t.Fatal("fixture did not retain output storage and its invocation")
	}
	checker := newFlowChecker(function)
	work := workBudget(maxFlowWork)
	checker.work = &work
	return checker, raw, invoke
}

func TestSendingChannelPublishesPayload(t *testing.T) {
	function := buildFlowFunction(t, `package flow
func run(outer chan chan int) {
	data, local := make(chan int, 1), make(chan int, 1)
	outer <- data
	data <- 1
	local <- 1
}`)
	checker := newFlowChecker(function)
	var channels []*ssa.MakeChan
	for _, instruction := range function.Blocks[0].Instrs {
		if channel, ok := instruction.(*ssa.MakeChan); ok {
			channels = append(channels, channel)
		}
	}
	if len(channels) != 2 {
		t.Fatal("fixture must allocate two local channels")
	}
	if !checker.channelMayBeShared(channels[0]) {
		t.Error("the channel sent to the caller-owned channel was treated as local")
	}
	if checker.channelMayBeShared(channels[1]) {
		t.Error("sending on a local channel was treated as publication")
	}
}
