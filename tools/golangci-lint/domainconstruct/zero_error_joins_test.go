package domainconstruct

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
)

func TestErrorJoinContextsStayIndependent(t *testing.T) {
	c, guard, returned := errorJoinFlow(t, `
if err != nil { err = &failure{} }
`)
	base := c.contextAt(returned.Block())
	contexts := make(map[*ssa.BasicBlock]flowContext)
	for block, context := range c.contexts {
		contexts[block] = context.clone()
	}
	for _, state := range []truth{isZero, notZero, isZero} {
		context := base.clone()
		if !c.assume(&context, returned.Results[1], state) {
			t.Fatal("independent assumption is unexpectedly impossible")
		}
		facts := maps.Clone(context.facts)
		if got := c.errorGuardChecked(guard, context); got != (state == isZero) {
			t.Errorf("forwarded error state %v: original error checked = %v", state, got)
		}
		if !context.possible || !maps.Equal(context.facts, facts) {
			t.Fatal("query changed its caller's assumptions")
		}
	}
	for block, before := range contexts {
		after := c.contextAt(block)
		if after.possible != before.possible || !maps.Equal(after.facts, before.facts) {
			t.Errorf("query changed cached facts for block %d", block.Index)
		}
	}
	if c.errorGuardChecked(guard, base) {
		t.Error("a previous query supplied an unchecked error's nilness")
	}
}

func TestErrorJoinProofBounds(t *testing.T) {
	for _, joins := range []int{8, 256} {
		t.Run(fmt.Sprintf("joins=%d", joins), func(t *testing.T) {
			var body strings.Builder
			for index := range joins {
				fmt.Fprintf(&body, "if flags[%d] { err = &failure{} }\n", index)
			}
			c, guard, returned := errorJoinFlow(t, body.String())
			context := c.contextAt(returned.Block()).clone()
			if !c.assume(&context, returned.Results[1], isZero) {
				t.Fatal("the join's nil error path must be feasible")
			}
			allocations := testing.AllocsPerRun(3, func() {
				c.resetWork()
				checked := c.errorGuardChecked(guard, context)
				if joins == 8 && !checked {
					t.Fatal("ordinary sequential error replacements lost the nil guard")
				}
			})
			// Large functions may retain a warning. They must not enumerate the
			// exponentially many paths through independent replacements.
			if allocations > 4000 {
				t.Errorf("error tracing across %d joins allocates %.0f times", joins, allocations)
			}
		})
	}
}

func TestErrorJoinChargesSparseCoverage(t *testing.T) {
	var source strings.Builder
	source.WriteString("package flow\nfunc run(uncertain error) []error {\nvalues := make([]error, 64)\n")
	for index := range 32 {
		fmt.Fprintf(&source, "values[%d] = uncertain\n", 2*index)
	}
	source.WriteString("return values\n}")
	fn := buildFlowFunction(t, source.String())
	c := newFlowChecker(fn)
	block := fn.Blocks[0]
	ret := block.Instrs[len(block.Instrs)-1].(*ssa.Return)
	view, known := c.collectionOf(ret.Results[0])
	if !known {
		t.Fatal("missing join argument view")
	}
	point, context := instructionPoint(ret), c.contextAt(block)
	work := workBudget(256)
	c.work = &work
	got := c.collectionElementsTruth(view, point, context, make(map[ssa.Value]bool), nil, make(map[collectionVisit]bool))
	if got != unknown || !work.exhausted() {
		t.Errorf("join truth = %v, remaining budget = %d, want unknown at the work limit", got, work)
	}
}

func TestErrorJoinClearUsesObservedRange(t *testing.T) {
	function := buildFlowFunction(t, `package flow
type failure struct{}
func (*failure) Error() string { return "failed" }
func run() []error {
	statuses := [3]error{2: &failure{}}
	first := statuses[:2]
	clear(first)
	return statuses[1:]
}`)
	checker := newFlowChecker(function)
	block := function.Blocks[0]
	var earlier ssa.Value
	for _, instruction := range block.Instrs {
		if call, ok := instruction.(*ssa.Call); ok {
			if builtin, ok := call.Call.Value.(*ssa.Builtin); ok && builtin.Name() == "clear" {
				earlier = call.Call.Args[0]
			}
		}
	}
	returned := block.Instrs[len(block.Instrs)-1].(*ssa.Return)
	observed, known := checker.collectionOf(returned.Results[0])
	if !known || earlier == nil {
		t.Fatal("missing the clear destination or observed range")
	}
	cleared, known := checker.collectionOf(earlier)
	if !known {
		t.Fatal("missing the cleared range")
	}
	// Two executions of one SSA slice can carry different bounds.
	observed.value = earlier
	point, context := instructionPoint(returned), checker.contextAt(block)
	for _, test := range []struct {
		view collectionView
		zero bool
	}{{cleared, true}, {observed, false}} {
		checker.resetWork()
		got := checker.collectionElementsTruth(test.view, point, context, make(map[ssa.Value]bool), nil, make(map[collectionVisit]bool))
		if (got == isZero) != test.zero {
			t.Errorf("range [%d,%d) proved zero = %v, want %v", test.view.start, test.view.end, got == isZero, test.zero)
		}
	}
}

func TestErrorJoinIgnoresEarlierIterationLength(t *testing.T) {
	function := buildFlowFunction(t, `package flow
func run(next func() int, err error) []error {
  if err == nil { return nil }
  statuses := make([]error, 1)
  for {
    n := next()
    if n == 0 {
      statuses[0] = err
      continue
    }
    return statuses[:n]
  }
}`)
	c := newFlowChecker(function)
	for _, block := range function.Blocks {
		ret, ok := block.Instrs[len(block.Instrs)-1].(*ssa.Return)
		if !ok {
			continue
		}
		view, ok := ret.Results[0].(*ssa.Slice)
		if !ok {
			continue
		}
		c.resetWork()
		// A prior iteration can store an error while the current slice is nonempty.
		if got := c.joinedErrorTruth(view, instructionPoint(ret), c.contextAt(block), make(map[ssa.Value]bool)); got != unknown {
			t.Errorf("join truth = %v, want unknown across iterations", got)
		}
		return
	}
	t.Fatal("fixture has no return with a loop-local slice length")
}

func errorJoinFlow(t testing.TB, body string) (*zeroChecker, *ssa.Extract, *ssa.Return) {
	t.Helper()
	function := buildFlowFunction(t, `package flow
type failure struct{}
func (*failure) Error() string { return "failed" }
func run(lookup func() (string, error), flags []bool) (string, error) {
  value, err := lookup()
`+body+`
  return value, err
}`)
	var guard *ssa.Extract
	var returned *ssa.Return
	for _, block := range function.Blocks {
		for _, instruction := range block.Instrs {
			switch value := instruction.(type) {
			case *ssa.Extract:
				if value.Index == 1 {
					guard = value
				}
			case *ssa.Return:
				returned = value
			}
		}
	}
	if guard == nil || returned == nil {
		t.Fatal("fixture lost its call's error or return")
	}
	return newFlowChecker(function), guard, returned
}
