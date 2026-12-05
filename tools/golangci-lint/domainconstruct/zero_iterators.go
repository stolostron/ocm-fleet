package domainconstruct

import (
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// A checked flag can establish the value written by a compiler-generated
// yield when the flag cannot become true without the write. Keep the proof
// to valid writes or a single definitely invalid write in the local body.
func (c *zeroChecker) iteratorGuardedWrite(call *ssa.CallCommon, location address, t types.Type, before flowPoint, context flowContext) (*zeroProblem, bool) {
	after := flowPoint{before.block, before.index + 1}
	for _, argument := range call.Args {
		closure, ok := argument.(*ssa.MakeClosure)
		if !ok {
			continue
		}
		function, ok := closure.Fn.(*ssa.Function)
		if !ok || function.Synthetic != "range-over-func yield" {
			continue
		}
		targetIndex := -1
		for index, binding := range closure.Bindings {
			if bound, ok := addressOf(binding); ok && sameStorage(bound, location) {
				targetIndex = index
			}
		}
		if targetIndex < 0 || c.iteratorReachesStorage(call, closure, targetIndex, location, before) {
			continue
		}
		target := function.FreeVars[targetIndex]
		var writes []*ssa.Store
		var failure *zeroProblem
		direct := true
		for _, reference := range *target.Referrers() {
			switch reference := reference.(type) {
			case *ssa.Store:
				if reference.Addr != target {
					direct = false
					continue
				}
				writes = append(writes, reference)
				if !c.returns[reference.Pos()] || context.statusMayChange {
					if problem := c.problem(reference.Val, nil, t, instructionPoint(reference), c.contextAt(reference.Block()), make(map[valueVisit]bool)); problem != nil {
						if !problem.possible && failure == nil {
							failure = problem.step("assignment", reference.Pos(), "iterator yield writes an invalid value")
						} else {
							direct = false
						}
					}
					direct = direct && !c.work.exhausted()
				}
			case *ssa.UnOp, *ssa.DebugRef:
			default:
				direct = false
			}
		}
		if !direct || len(writes) == 0 || failure != nil && len(writes) != 1 {
			continue
		}
		for index, binding := range closure.Bindings {
			flag, ok := binding.(*ssa.Alloc)
			if !ok || c.iteratorReachesStorage(call, closure, index, address{root: flag}, before) {
				continue
			}
			for value, state := range context.facts {
				read, desired := guardRead(value, state)
				if read == nil || read.X != flag || desired == nil || zeroConstant(desired) ||
					!c.zeroBefore(flag, before, make(map[flowPoint]bool)) ||
					!c.storageUnchanged(address{root: flag}, after, instructionPoint(read), make(map[*ssa.BasicBlock]bool)) {
					continue
				}
				matched, paired := false, true
				capture := function.FreeVars[index]
				for _, reference := range *capture.Referrers() {
					switch reference := reference.(type) {
					case *ssa.DebugRef:
						continue
					case *ssa.UnOp:
						if reference.Op == token.MUL && reference.X == capture {
							continue
						}
					}
					store, ok := reference.(*ssa.Store)
					if !ok || store.Addr != capture {
						paired = false
						break
					}
					constant, ok := store.Val.(*ssa.Const)
					if !ok {
						paired = false
						break
					}
					if constant.String() != desired.String() {
						continue
					}
					matched = true
					if !c.hasDominatingIteratorWrite(writes, store) {
						paired = false
						break
					}
				}
				if matched && paired {
					return failure, true
				}
			}
		}
	}
	return nil, false
}

func (c *zeroChecker) hasDominatingIteratorWrite(writes []*ssa.Store, flag *ssa.Store) bool {
	for _, write := range writes {
		if !c.work.take() {
			return false
		}
		if !write.Block().Dominates(flag.Block()) {
			continue
		}
		if write.Block() != flag.Block() {
			return true
		}
		// Both instruction lookups scan this block.
		if !c.work.charge(2 * len(flag.Block().Instrs)) {
			return false
		}
		if instructionPoint(write).index < instructionPoint(flag).index {
			return true
		}
	}
	return false
}

// Reachability through the iterator or a different yield capture can invalidate
// the pairing, independently of the writes checked through the direct capture.
func (c *zeroChecker) iteratorReachesStorage(call *ssa.CallCommon, yield *ssa.MakeClosure, captureIndex int, location address, before flowPoint) bool {
	target := mutationTarget{address: location}
	active := make(map[ssa.Value]bool)
	if c.writesThroughPublication(call, target, before) || c.mayReferenceStorage(call.Value, target, before, active) {
		return true
	}
	for index, binding := range yield.Bindings {
		if index != captureIndex && c.mayReferenceStorage(binding, target, before, active) {
			return true
		}
	}
	for _, argument := range call.Args {
		if argument != yield && c.mayReferenceStorage(argument, target, before, active) {
			return true
		}
	}
	return false
}

func guardRead(value ssa.Value, state truth) (*ssa.UnOp, *ssa.Const) {
	if comparison, ok := value.(*ssa.BinOp); ok && (comparison.Op == token.EQL && state == notZero || comparison.Op == token.NEQ && state == isZero) {
		for _, pair := range [][2]ssa.Value{{comparison.X, comparison.Y}, {comparison.Y, comparison.X}} {
			if read, ok := pair[0].(*ssa.UnOp); ok && read.Op == token.MUL {
				if desired, ok := pair[1].(*ssa.Const); ok {
					return read, desired
				}
			}
		}
	}
	if read, ok := value.(*ssa.UnOp); ok && read.Op == token.MUL && state == notZero {
		if basic, ok := read.Type().Underlying().(*types.Basic); ok && basic.Info()&types.IsBoolean != 0 {
			return read, ssa.NewConst(constant.MakeBool(true), types.Typ[types.Bool])
		}
	}
	return nil, nil
}

func (c *zeroChecker) zeroBefore(storage *ssa.Alloc, point flowPoint, seen map[flowPoint]bool) bool {
	if seen[point] {
		return true
	}
	seen[point] = true
	// A reaching reset or allocation must precede any possible write, even
	// when the previous execution of the iterator came from a back edge.
	location := address{root: storage}
	checkedSharing := false
	for index := point.index - 1; index >= 0; index-- {
		if !c.work.take() {
			return false
		}
		instruction := point.block.Instrs[index]
		if instruction == storage {
			return true
		}
		if !checkedSharing && storageHandoff(instruction) {
			if c.storageAffectedByHandoff(mutationTarget{address: location}, flowPoint{point.block, index + 1}) {
				return false
			}
			checkedSharing = true
		}
		if store, ok := instruction.(*ssa.Store); ok {
			target, known := c.collectionAddress(store.Addr)
			if known && sameStorage(target, location) {
				value, constant := store.Val.(*ssa.Const)
				return constant && zeroConstant(value)
			}
			if !known && storeTypeMayOverwrite(store.Val.Type(), storageType(location)) &&
				c.storeMayOverlap(store.Addr, mutationTarget{address: location}, make(map[ssa.Value]bool)) {
				return false
			}
		}
		if call, ok := instruction.(ssa.CallInstruction); ok {
			if _, scheduled := call.(*ssa.Defer); !scheduled && c.callMayMutate(call.Common(), location, flowPoint{point.block, index}) {
				return false
			}
		}
	}
	for _, predecessor := range point.block.Preds {
		if !c.work.take() || !c.zeroBefore(storage, flowPoint{predecessor, len(predecessor.Instrs)}, seen) {
			return false
		}
	}
	return len(point.block.Preds) != 0
}
