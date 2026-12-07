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

func StoreIntoCallerMapBatches(r ShallowRecord, batches map[string][]shallowView) {
	for _, batch := range batches {
		batch[0].Items = r.view.Items // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: assignment"
	}
}

func StoreIntoLocalMapBatches(r ShallowRecord) {
	batches := map[string][]shallowView{"a": make([]shallowView, 1)}
	for _, batch := range batches {
		batch[0].Items = r.view.Items
	}
}

type rowBatch struct{ Rows []shallowView }

func CopyIntoCallerBatch(r ShallowRecord, batch rowBatch) {
	copy(batch.Rows[:1], r.rows[:1]) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: copy"
}

func CopyIntoSelectedBatch(r ShallowRecord, batch rowBatch, fresh bool) {
	if fresh {
		batch = rowBatch{Rows: make([]shallowView, 1)}
	}
	copy(batch.Rows[:1], r.rows[:1]) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: possible;.*operation: copy"
}

func CopyIntoLocalBatch(r ShallowRecord, batch rowBatch) {
	batch = rowBatch{Rows: make([]shallowView, 1)}
	copy(batch.Rows[:1], r.rows[:1])
}

type arrayBatch struct{ Rows [1]shallowView }

func CopyIntoCallerArrayField(r ShallowRecord, batch *arrayBatch) {
	copy(batch.Rows[:], r.rows[:1]) // want "(?s)rule: domainconstruct[.]mutable-exposure; certainty: known;.*operation: copy"
}

func CopyIntoLocalArrayField(r ShallowRecord, batch arrayBatch) {
	copy(batch.Rows[:], r.rows[:1])
}

func CopyIntoCallerBoundedPrefix(r ShallowRecord, dst []shallowView, start int) {
	src := []shallowView{{Items: []int{1}}, {Items: r.view.Items}}
	prefix := dst[start:1]
	copy(prefix, src)
}
