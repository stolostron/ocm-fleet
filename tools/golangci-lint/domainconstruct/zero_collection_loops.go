package domainconstruct

import (
	"go/token"
	"go/types"
	"iter"
	"slices"

	"golang.org/x/tools/go/ssa"
)

type collectionLoopFill struct {
	complete    bool
	fieldStores bool
	handoff     ssa.Instruction
}

// filledByLoop recognizes one complete sequential fill. The loop must have no
// break into its exit and must write every element on every back edge. Error
// checks after an assignment are evaluated at the back edge, so early returns
// on parse failure do not invalidate a successful fill. References in each
// element are observed at use. A handoff on a fill with shared backing storage
// can expose an intervening write.
func (c *zeroChecker) filledByLoop(view collectionView, projection []int, t types.Type,
	header, exit *ssa.BasicBlock, use flowPoint, mode valueUse, seen map[valueVisit]bool) collectionLoopFill {
	if view.dynamicStart || len(exit.Preds) != 1 || len(header.Instrs) == 0 || !c.work.take() {
		return collectionLoopFill{}
	}
	branch, ok := header.Instrs[len(header.Instrs)-1].(*ssa.If)
	if !ok || header.Succs[1] != exit {
		return collectionLoopFill{}
	}
	condition, ok := branch.Cond.(*ssa.BinOp)
	if !ok || condition.Op != token.LSS || !sequentialIndex(condition.X, header) || !c.lengthCoversView(condition.Y, view) {
		return collectionLoopFill{}
	}
	var backEdges []*ssa.BasicBlock
	for _, predecessor := range header.Preds {
		if header.Dominates(predecessor) {
			backEdges = append(backEdges, predecessor)
		}
	}
	if len(backEdges) == 0 {
		return collectionLoopFill{}
	}
	assignments := make(map[*ssa.Store][]int)
	selected := append(slices.Clone(view.storage.path), -1)
	selected = append(selected, projection...)
	fieldStores := false
	var handoffs []flowPoint
	for _, block := range header.Parent().Blocks {
		if !header.Dominates(block) || exit.Dominates(block) {
			continue
		}
		for index, instruction := range block.Instrs {
			if !c.work.take() {
				return collectionLoopFill{}
			}
			if _, scheduled := instruction.(*ssa.Defer); scheduled {
				continue
			}
			if storageHandoff(instruction) {
				handoffs = append(handoffs, flowPoint{block, index})
			}
			if call, ok := instruction.(ssa.CallInstruction); ok {
				point := flowPoint{block, index}
				if builtin, builtinCall := call.Common().Value.(*ssa.Builtin); builtinCall {
					if builtin.Name() == "copy" || builtin.Name() == "append" || builtin.Name() == "clear" {
						if c.mayReferenceStorage(call.Common().Args[0], mutationTarget{view.storage, &elementRange{view.start, view.end}}, point, make(map[ssa.Value]bool)) {
							return collectionLoopFill{}
						}
					}
				} else if c.collectionMutation(call.Common(), view, point) != mutationReadOnly {
					return collectionLoopFill{}
				}
			}
			if store, ok := instruction.(*ssa.Store); ok {
				if location, ok := c.collectionAddress(store.Addr); ok && location.root == view.storage.root && pathPrefix(location.path, view.storage.path) {
					if !storagePathsOverlap(location.path, selected) {
						continue // A write to a sibling cannot affect the selected field.
					}
					targetAddress := store.Addr
					for {
						field, ok := targetAddress.(*ssa.FieldAddr)
						if !ok {
							break
						}
						targetAddress = field.X
					}
					indexed, ok := targetAddress.(*ssa.IndexAddr)
					if !ok || indexed.Index != condition.X {
						return collectionLoopFill{}
					}
					target, ok := c.collectionOf(indexed.X)
					if !ok || target.dynamicStart || target.start != 0 || !sameStorage(target.storage, view.storage) {
						return collectionLoopFill{}
					}
					path := location.path[len(view.storage.path)+1:]
					assignments[store] = path
					fieldStores = fieldStores || len(path) != 0
				} else if c.mayReferenceStorage(store.Addr, mutationTarget{view.storage, &elementRange{view.start, view.end}}, flowPoint{block, index}, make(map[ssa.Value]bool)) {
					return collectionLoopFill{}
				}
			}
		}
	}
	if len(assignments) == 0 {
		return collectionLoopFill{}
	}
	if !c.filledLoopValue(t, projection, header, backEdges, assignments, use, mode, seen, fieldStores) {
		return collectionLoopFill{fieldStores: len(projection) == 0 && fieldStores && c.structuralLoopRow(t)}
	}
	// A handoff on a path that leaves the function cannot affect this fill's
	// normal exit. Sharing must also reach the handoff itself.
	storage := mutationTarget{view.storage, &elementRange{view.start, view.end}}
	for _, handoff := range handoffs {
		if c.blockReachedFromPredecessors(handoff.block, backEdges) == notZero &&
			c.storageAffectedByHandoff(storage, flowPoint{handoff.block, handoff.index + 1}) {
			if !c.work.exhausted() && !borrowedRoot(view.storage.root) {
				return collectionLoopFill{handoff: handoff.block.Instrs[handoff.index]}
			}
			return collectionLoopFill{}
		}
	}
	return collectionLoopFill{complete: !c.work.exhausted()}
}

// A whole row can be filled by one store or by stores to every observed field.
func (c *zeroChecker) filledLoopValue(t types.Type, projection []int, header *ssa.BasicBlock, backEdges []*ssa.BasicBlock,
	assignments map[*ssa.Store][]int, use flowPoint, mode valueUse, values map[valueVisit]bool, fieldStores bool) bool {
	complete := true
	mode = c.useForType(t, mode)
	for _, backEdge := range backEdges {
		context := c.contextAt(backEdge).clone()
		context.use = mode
		c.assumeEdge(&context, backEdge, header)
		if !c.filledOnPaths(t, projection, header, backEdge, assignments, use, context, values, make(map[*ssa.BasicBlock]bool)) {
			complete = false
			break
		}
	}
	if complete || !fieldStores || c.work.exhausted() || !c.structuralLoopRow(t) {
		return complete
	}
	if mode.json() && !c.jsonShape.selection(t).complete {
		return false
	}
	for field := range c.jsonShape.fields(t, mode.json()) {
		if !c.work.take() {
			return false
		}
		fieldType := field.field.Type()
		if c.interestingType(fieldType) {
			path := append(slices.Clone(projection), field.indices...)
			if field.indirect || !c.filledLoopValue(fieldType, path, header, backEdges, assignments, use, mode.forField(field), values, true) {
				return false
			}
		}
	}
	return true
}

func (c *zeroChecker) structuralLoopRow(t types.Type) bool {
	_, structure := t.Underlying().(*types.Struct)
	return structure && optionalPayload(t) == nil && c.policies.lookup(t) == nil
}

func (c *zeroChecker) storageSharedBefore(storage mutationTarget, point flowPoint) bool {
	return c.storageReachableBefore(storage, point, false)
}

func (c *zeroChecker) storageAffectedByHandoff(storage mutationTarget, point flowPoint) bool {
	return c.storageReachableBefore(storage, point, true)
}

func (c *zeroChecker) storageReachableBefore(storage mutationTarget, point flowPoint, requireHandoff bool) bool {
	if !requireHandoff && borrowedRoot(storage.root) {
		return true
	}
	pending := []flowPoint{point}
	seen := make(map[flowPoint]bool)
	for len(pending) != 0 {
		point, pending = pending[len(pending)-1], pending[:len(pending)-1]
		if seen[point] {
			continue
		}
		seen[point] = true
		for index := point.index - 1; index >= 0; index-- {
			if !c.work.take() {
				return true
			}
			before := flowPoint{point.block, index}
			instruction := point.block.Instrs[index]
			if launch, ok := instruction.(*ssa.Go); ok && c.mutationIn(launch.Common(), storage, before) != mutationReadOnly {
				return true
			}
			values := c.publishedValues(instruction)
			if requireHandoff {
				values = c.handoffValues(instruction)
			}
			for value := range values {
				if c.mayReferenceStorage(value, storage, before, make(map[ssa.Value]bool)) {
					return true
				}
			}
		}
		for _, predecessor := range point.block.Preds {
			pending = append(pending, flowPoint{predecessor, len(predecessor.Instrs)})
		}
	}
	return false
}

// A handoff can involve a writer through a channel visible outside these
// local operations or through a launched callback's capture.
func (c *zeroChecker) handoffValues(instruction ssa.Instruction) iter.Seq[ssa.Value] {
	return func(yield func(ssa.Value) bool) {
		switch i := instruction.(type) {
		case *ssa.Send:
			if c.channelMayBeShared(i.Chan) {
				yield(i.X)
			}
		case *ssa.Select:
			for _, state := range i.States {
				if state.Send != nil && c.channelMayBeShared(state.Chan) && !yield(state.Send) {
					return
				}
			}
		case *ssa.Call:
			common := i.Common()
			if receiver, method := synchronizationMethod(common); receiver == "WaitGroup" && method == "Go" {
				if callback := contractArgument(common, 0); callback != nil {
					yield(callback)
				}
			}
		}
	}
}

func (c *zeroChecker) channelMayBeShared(channel ssa.Value) bool {
	for {
		alias, ok := channel.(*ssa.ChangeType)
		if !ok {
			break
		}
		if !c.work.take() {
			return true
		}
		channel = alias.X
	}
	if _, local := channel.(*ssa.MakeChan); !local {
		return true
	}
	return c.channelHasExternalUse(channel)
}

// Sends, receives, and directional aliases of a private queue are local
// operations. Other uses can expose it without any proof of queue order.
func (c *zeroChecker) channelHasExternalUse(channel ssa.Value) bool {
	for _, reference := range *channel.Referrers() {
		if !c.work.take() {
			return true
		}
		switch use := reference.(type) {
		case *ssa.Send:
			if use.X != channel {
				continue
			}
		case *ssa.Select:
			if !slices.ContainsFunc(use.States, func(state *ssa.SelectState) bool { return state.Send == channel }) {
				continue
			}
		case *ssa.DebugRef:
			continue
		case *ssa.UnOp:
			if use.Op == token.ARROW {
				continue
			}
		case *ssa.ChangeType:
			if use.X == channel && !c.channelHasExternalUse(use) {
				continue
			}
		case *ssa.Call:
			if builtin, ok := use.Common().Value.(*ssa.Builtin); ok {
				switch builtin.Name() {
				case "close", "len", "cap":
					continue
				}
			}
		}
		return true
	}
	return false
}

// publishedValues yields values made accessible outside the current function.
func (c *zeroChecker) publishedValues(instruction ssa.Instruction) iter.Seq[ssa.Value] {
	return func(yield func(ssa.Value) bool) {
		switch i := instruction.(type) {
		case *ssa.Call:
			common := i.Common()
			if receiver, method := synchronizationMethod(common); receiver == "WaitGroup" && method == "Go" {
				if callback := contractArgument(common, 0); callback != nil && !yield(callback) {
					return
				}
			}
			if fact := c.callContract(common); fact != nil {
				for _, effect := range fact.Effects {
					if !effect.Publishes {
						continue
					}
					if value := contractArgument(common, effect.Parameter); value != nil && !yield(value) {
						return
					}
				}
			}
		case *ssa.Send:
			yield(i.X)
		case *ssa.Select:
			for _, state := range i.States {
				if state.Send != nil && !yield(state.Send) {
					return
				}
			}
		case *ssa.Store:
			target, known := addressOf(i.Addr)
			borrowed := borrowedRoot(target.root)
			if !known || pointerAssertion(target.root) != nil {
				borrowed = c.borrowedReference(i.Addr)
			}
			if borrowed {
				yield(i.Val)
			}
		case *ssa.MapUpdate:
			if c.borrowedReference(i.Map) && yield(i.Key) {
				yield(i.Value)
			}
		}
	}
}

func (c *zeroChecker) borrowedReference(value ssa.Value) bool {
	work := workBudget(maxInferenceWork)
	return c.borrowedReferenceOrigin(value, make(map[*ssa.Phi]bool), &work)
}

func (c *zeroChecker) borrowedReferenceOrigin(value ssa.Value, seen map[*ssa.Phi]bool, work *workBudget) bool {
	if !work.take() {
		return true // An unexamined origin may publish the value.
	}
	if assertion := pointerAssertion(value); assertion != nil {
		return c.borrowedReferenceOrigin(assertion.X, seen, work)
	}
	switch value := value.(type) {
	case *ssa.Phi:
		if seen[value] {
			return false
		}
		seen[value] = true
		for _, incoming := range value.Edges {
			if c.borrowedReferenceOrigin(incoming, seen, work) {
				return true
			}
		}
	case *ssa.ChangeType:
		return c.borrowedReferenceOrigin(value.X, seen, work)
	case *ssa.ChangeInterface:
		return c.borrowedReferenceOrigin(value.X, seen, work)
	case *ssa.MakeInterface:
		return c.borrowedReferenceOrigin(value.X, seen, work)
	case *ssa.Field:
		return c.borrowedReferenceOrigin(value.X, seen, work)
	case *ssa.FieldAddr:
		return c.borrowedReferenceOrigin(value.X, seen, work)
	case *ssa.IndexAddr:
		return c.borrowedReferenceOrigin(value.X, seen, work)
	case *ssa.Slice:
		return c.borrowedReferenceOrigin(value.X, seen, work)
	case *ssa.UnOp:
		if value.Op == token.MUL {
			// A local copy of a borrowed aggregate retains its reference
			// fields when the only store assigned the whole aggregate.
			if location, known := addressOf(value.X); known && len(location.path) != 0 {
				writes := c.stores[location.root]
				if len(writes) == 1 && len(writes[0].target.path) == 0 && borrowedRoot(writes[0].value) {
					return true
				}
			}
			return c.borrowedReferenceOrigin(value.X, seen, work)
		}
	}
	return borrowedRoot(value)
}

func (c *zeroChecker) filledOnPaths(t types.Type, projection []int, header, block *ssa.BasicBlock, assignments map[*ssa.Store][]int, use flowPoint, context flowContext, values map[valueVisit]bool, seen map[*ssa.BasicBlock]bool) bool {
	if block == header || seen[block] || !c.work.take() {
		return false
	}
	seen[block] = true
	defer delete(seen, block)
	for _, instruction := range slices.Backward(block.Instrs) {
		store, _ := instruction.(*ssa.Store)
		if written, found := assignments[store]; found && storagePathsOverlap(written, projection) {
			if !pathPrefix(projection, written) {
				return false // A descendant store cannot establish the whole selected value.
			}
			// One SSA allocation site can create a different pointee on each
			// iteration. A later iteration can clear an older pointee through
			// a carried alias. Detecting that write needs iteration-specific
			// history. A deferred consumer also needs its cleanup position.
			return c.problem(store.Val, projection[len(written):], t, use, context, values) == nil && !c.work.exhausted()
		}
	}
	found := false
	for index, predecessor := range block.Preds {
		edge := c.edgeContext(context, block, index)
		if !edge.possible {
			continue
		}
		found = true
		if !c.filledOnPaths(t, projection, header, predecessor, assignments, use, edge, values, seen) {
			return false
		}
	}
	return found
}

func sequentialIndex(value ssa.Value, header *ssa.BasicBlock) bool {
	phi, direct := value.(*ssa.Phi)
	initial := int64(0)
	if !direct {
		increment, ok := value.(*ssa.BinOp)
		if !ok || increment.Op != token.ADD {
			return false
		}
		one, known := integerValue(increment.Y)
		phi, ok = increment.X.(*ssa.Phi)
		if !ok || !known || one != 1 {
			return false
		}
		initial = -1
	}
	if phi.Block() != header {
		return false
	}
	entry, back := false, false
	for _, incoming := range phi.Edges {
		if number, known := integerValue(incoming); known && number == initial {
			entry = true
			continue
		}
		if direct {
			increment, ok := incoming.(*ssa.BinOp)
			if !ok || increment.Op != token.ADD || increment.X != phi {
				return false
			}
			one, known := integerValue(increment.Y)
			if !known || one != 1 {
				return false
			}
		} else if incoming != value {
			return false
		}
		back = true
	}
	return entry && back
}

func (c *zeroChecker) lengthCoversView(length ssa.Value, view collectionView) bool {
	return c.lengthCoversViewSeen(length, view, make(map[ssa.Value]bool))
}

func (c *zeroChecker) lengthCoversViewSeen(length ssa.Value, view collectionView, seen map[ssa.Value]bool) bool {
	if length == nil || seen[length] {
		return false
	}
	seen[length] = true
	if number, known := integerValue(length); known {
		return view.end >= 0 && number >= view.end
	}
	if view.lengthBase == 0 && sameLength(length, view.length) {
		return true
	}
	if call, ok := length.(*ssa.Call); ok {
		if builtin, ok := call.Call.Value.(*ssa.Builtin); ok && builtin.Name() == "len" {
			if call.Call.Args[0] == view.value && view.start == 0 {
				return true
			}
			if bound, ok := c.collectionOf(call.Call.Args[0]); ok && sameStorage(bound.storage, view.storage) && bound.start == 0 {
				return view.end >= 0 && bound.guaranteedEnd() >= view.end ||
					bound.lengthBase == view.lengthBase && sameLength(bound.length, view.length)
			}
			if producer, result, ok := resultProducer(call.Call.Args[0]); ok {
				if fact := c.callContract(&producer.Call); fact != nil {
					for _, bound := range fact.Lengths {
						if bound.Result != result {
							continue
						}
						if bound.Length.Parameter < 0 {
							return view.end >= 0 && bound.Length.Constant >= view.end
						}
						argument := contractArgument(&producer.Call, bound.Length.Parameter)
						if !bound.Length.FromLen {
							return c.lengthCoversViewSeen(argument, view, seen)
						}
						if size, ok := view.length.(*ssa.Call); ok && view.lengthBase == 0 {
							if builtin, ok := size.Call.Value.(*ssa.Builtin); ok && builtin.Name() == "len" && sameSliceValue(size.Call.Args[0], argument) {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

func sameLength(first, second ssa.Value) bool {
	if first == nil || second == nil {
		return false
	}
	if first == second {
		return true
	}
	left, leftCall := first.(*ssa.Call)
	right, rightCall := second.(*ssa.Call)
	if leftCall && rightCall {
		leftBuiltin, leftLen := left.Call.Value.(*ssa.Builtin)
		rightBuiltin, rightLen := right.Call.Value.(*ssa.Builtin)
		return leftLen && rightLen && leftBuiltin.Name() == "len" && rightBuiltin.Name() == "len" && sameSliceValue(left.Call.Args[0], right.Call.Args[0])
	}
	return false
}

func sameSliceValue(first, second ssa.Value) bool {
	if first == second {
		return true
	}
	if left, ok := first.(*ssa.Field); ok {
		if right, ok := second.(*ssa.Field); ok && left.Field == right.Field {
			return sameSliceValue(left.X, right.X)
		}
	}
	left, leftLoad := first.(*ssa.UnOp)
	right, rightLoad := second.(*ssa.UnOp)
	if !leftLoad || !rightLoad || left.Op != token.MUL || right.Op != token.MUL || left.Block() != right.Block() {
		return false
	}
	leftAddress, leftKnown := addressOf(left.X)
	rightAddress, rightKnown := addressOf(right.X)
	if !leftKnown || !rightKnown || !sameStorage(leftAddress, rightAddress) {
		return false
	}
	start, end := instructionPoint(left).index, instructionPoint(right).index
	if start > end {
		start, end = end, start
	}
	// Repeated field loads describe the same header only before intervening
	// writes or calls can change it, including through an alias.
	for _, instruction := range left.Block().Instrs[start+1 : end] {
		if sharedStorage(leftAddress.root) && channelHandoff(instruction) {
			return false
		}
		if _, store := instruction.(*ssa.Store); store {
			return false
		}
		if call, ok := instruction.(ssa.CallInstruction); ok {
			builtin, builtinCall := call.Common().Value.(*ssa.Builtin)
			if !builtinCall || builtin.Name() != "len" && builtin.Name() != "cap" {
				return false
			}
		}
	}
	return true
}
