package protection

func CopyIntoCallerSliceInTypeSwitch(r ShallowRecord, arg any) {
	switch out := arg.(type) {
	case [][]int:
		copy(out[:1], [][]int{r.view.Items}) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: copy"
	}
}

func CopyIntoLocalSliceInTypeSwitch(r ShallowRecord) {
	var arg any = make([][]int, 1)
	switch out := arg.(type) {
	case [][]int:
		copy(out[:1], [][]int{r.view.Items})
	}
}

func CopyIntoBranchSelectedSliceElement(r ShallowRecord, rows [][][]int, fresh bool) {
	if fresh {
		rows = [][][]int{{{1}}}
	}
	copy(rows[0][:1], [][]int{r.view.Items}) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: copy"
}

type sliceSink struct{ Items []int }

func StoreThroughBranchSelectedSliceElement(r ShallowRecord, sinks []*sliceSink, fresh bool) {
	if fresh {
		sinks = []*sliceSink{{}}
	}
	sinks[0].Items = r.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: assignment"
}

func StoreThroughLocalSliceElement(r ShallowRecord) {
	sinks := []*sliceSink{{}}
	sinks[0].Items = r.view.Items
}

type wrappedSink struct {
	Sink *sliceSink
	Tags []int
}

func StoreThroughCopiedBranchSelectedRow(r ShallowRecord, sinks []wrappedSink, fresh bool) {
	if fresh {
		sinks = []wrappedSink{{Sink: &sliceSink{}, Tags: r.view.Items}}
	}
	row := sinks[0]
	row.Sink.Items = r.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: assignment"
}
