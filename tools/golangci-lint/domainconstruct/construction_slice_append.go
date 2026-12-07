package domainconstruct

import (
	"go/ast"
	"go/constant"
)

// The result retains the old elements through either backing. References in
// the new elements are checked at the append's arguments.
func (c *checker) repackedAppend(call *ast.CallExpr, ancestors []ast.Node) *repackedSlice {
	prefix, owner := c.repackedSource(call.Args[0], ancestors)
	if prefix == nil || owner.policy != nil {
		return nil
	}
	added := int64(unknownSliceBound)
	if count := c.appendCount(call); count != nil {
		if length, ok := constant.Int64Val(count); ok {
			added = length
		}
	} else if call.Ellipsis.IsValid() {
		added = c.sliceLength(call.Args[1])
	}
	if added == 0 {
		return prefix
	}
	result := &repackedSlice{missing: prefix.missing}
	for _, view := range prefix.views {
		end := int64(unknownSliceBound)
		if !view.dynamicLow && view.end != unknownSliceBound && added != unknownSliceBound {
			end = view.end + added
		}
		needsAllocation := end != unknownSliceBound && view.limit != unknownSliceBound && end > view.limit ||
			added > 0 && view.endsAtBackingLimit
		fits := !needsAllocation && !view.dynamicLimit && end != unknownSliceBound && view.limit != unknownSliceBound
		if !needsAllocation {
			result.views = append(result.views, c.appendIntoBacking(view, end, ancestors))
		}
		if !fits {
			result.views = append(result.views, c.appendIntoAllocation(call, view, end, ancestors))
		}
		if len(result.views) > maxLocalSliceViews {
			result.views = result.views[:maxLocalSliceViews]
			result.missing = true
			break
		}
	}
	return result
}

func (c *checker) appendIntoBacking(view storageSliceView, end int64, ancestors []ast.Node) storageSliceView {
	tail := storageSliceView{storageSliceSpan: storageSliceSpan{origin: view.origin, low: view.end, end: end, limit: view.limit}}
	if view.dynamicLow || view.end == unknownSliceBound {
		tail.low = view.low
		tail.dynamicLow = true
	}
	view, _ = c.sliceViewAfterWrite(view, sliceWrite{kind: sliceClear}, []storageSliceView{tail}, false, ancestors)
	view.end = end
	view.originalEnd, view.endsAtBackingLimit = false, false
	return view
}

func (c *checker) appendIntoAllocation(call *ast.CallExpr, prefix storageSliceView, end int64, ancestors []ast.Node) storageSliceView {
	source := &repackedSlice{views: []storageSliceView{prefix}}
	view := storageSliceView{storageSliceSpan: storageSliceSpan{
		origin: call, end: repackedLength(source), limit: unknownSliceBound, originalEnd: true,
	}}
	write := sliceWrite{
		kind: sliceCopy, source: source,
		element: c.sliceMemberInView(prefix, sliceRead{count: unknownSliceBound}, nil, ancestors),
	}
	view, _ = c.sliceViewAfterWrite(view, write, []storageSliceView{view}, false, ancestors)
	view.end = end
	if end != unknownSliceBound {
		view.end -= prefix.low
	}
	return view
}
