package resourcemanager

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

// DispatchMany sends ready outbox work in bounded batches, filling agents by
// target count. Distinct agents can receive a batch concurrently. Native prepared
// sessions survive batch boundaries and stale-checkpoint retries.
// This sends already accepted work without appending evidence or repeating
// caller authorization. Acknowledged outbox records are skipped.
func (m *Manager) DispatchMany(ctx context.Context, ids []DispatchID, maxTargets int) error {
	if maxTargets <= 0 || maxTargets > 256 {
		return errors.New("target budget must be between 1 and 256")
	}
	ready, failures := m.readyDispatches(ids)
	assembly, err := m.BeginDeliveryAssembly(ctx, ready)
	if err != nil {
		return errors.Join(failures, err)
	}
	defer assembly.Close()
	for {
		batch, err := assembly.Next(ctx, maxTargets)
		if err != nil {
			return errors.Join(failures, err)
		}
		if len(batch) == 0 {
			return failures
		}
		results := make([]error, len(batch))
		var workers sync.WaitGroup
		for i, prepared := range batch {
			workers.Add(1)
			go func() { defer workers.Done(); results[i] = assembly.Send(ctx, prepared) }()
		}
		workers.Wait()
		for i, err := range results {
			if errors.Is(err, protocol.ErrAssemblyViewStale) {
				// A different in-flight cohort may have advanced this one agent.
				// Repin its work, preserving every other recipient's preparation.
				var pending []DispatchID
				for _, work := range batch[i].work {
					pending = append(pending, work.dispatch)
				}
				err = m.dispatchRepinned(ctx, pending, maxTargets)
			}
			if err != nil {
				failures = errors.Join(failures, fmt.Errorf("agent %q: %w", batch[i].Agent, err))
			}
		}
	}
}

func (m *Manager) readyDispatches(ids []DispatchID) ([]DispatchID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ready []DispatchID
	var failures error
	seen := make(map[DispatchID]struct{}, len(ids))
	for _, id := range ids {
		if _, duplicate := seen[id]; duplicate {
			failures = errors.Join(failures, fmt.Errorf("duplicate dispatch %d", id))
			continue
		}
		seen[id] = struct{}{}
		dispatch, exists := m.dispatches[id]
		if !exists {
			failures = errors.Join(failures, fmt.Errorf("dispatch %d: %w", id, ErrUnknownDispatch))
			continue
		}
		if dispatch.State == dispatchAcknowledged {
			continue
		}
		if m.agents[dispatch.TargetID] == nil {
			failures = errors.Join(failures, fmt.Errorf("target %q: %w", dispatch.TargetID, ErrAgentUnavailable))
			continue
		}
		ready = append(ready, id)
	}
	return ready, failures
}

func (m *Manager) dispatchRepinned(ctx context.Context, ids []DispatchID, maxTargets int) error {
	for range 3 {
		assembly, err := m.BeginDeliveryAssembly(ctx, ids)
		if err != nil {
			return err
		}
		for {
			batch, nextErr := assembly.Next(ctx, maxTargets)
			if nextErr != nil {
				err = errors.Join(err, nextErr)
				break
			}
			if len(batch) == 0 {
				break
			}
			for _, prepared := range batch {
				if sendErr := assembly.Send(ctx, prepared); sendErr != nil {
					err = errors.Join(err, sendErr)
				}
			}
		}
		assembly.Close()
		if !errors.Is(err, protocol.ErrAssemblyViewStale) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return protocol.ErrAssemblyViewStale
}

// Send correlates and records one agent's outcome. Lost replies leave the
// outbox pending; a subsequent normal delivery response supplies the full relevant
// cursor vector. No retry re-registers evidence or polls a checkpoint endpoint.
func (a *DeliveryAssembly) Send(ctx context.Context, prepared PreparedDelivery) error {
	if prepared.Failure != nil {
		return prepared.Failure
	}
	if prepared.route == nil {
		return errors.New("prepared delivery has no route")
	}
	route := prepared.route
	route.mu.Lock()
	defer route.mu.Unlock()
	var previousStale string
	var failures error
	for range 256 {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		a.manager.mu.Lock()
		pending := prepared.work[:0:0]
		for _, work := range prepared.work {
			if a.manager.dispatches[work.dispatch].State != dispatchAcknowledged {
				pending = append(pending, work)
			}
		}
		a.manager.mu.Unlock()
		if len(pending) == 0 {
			return failures
		}
		route.cacheMu.Lock()
		version := route.version
		route.cacheMu.Unlock()
		if prepared.version != version || len(pending) != len(prepared.work) {
			var err error
			prepared, err = a.refresh(ctx, pending)
			if err != nil {
				return errors.Join(failures, err)
			}
		}
		outcome, err := route.agent.DeliverBatch(ctx, prepared.Package)
		if err != nil {
			return errors.Join(failures, err)
		}
		if err := validateDeliveryOutcome(prepared.Package, outcome); err != nil {
			return errors.Join(failures, err)
		}
		a.mu.Lock()
		err = a.observe(ctx, route, prepared.Package, outcome)
		a.mu.Unlock()
		if err != nil {
			return errors.Join(failures, err)
		}
		if !outcome.State.Complete {
			if outcome.State.Failure.Code != protocol.FailureStale {
				return errors.Join(failures, outcome.State.Failure)
			}
			encoded, err := protocol.MarshalCanonical(outcome.Progress)
			if err != nil {
				return errors.Join(failures, err)
			}
			if string(encoded) == previousStale {
				return errors.Join(failures, outcome.State.Failure)
			}
			previousStale = string(encoded)
			prepared, err = a.refresh(ctx, pending)
			if err != nil {
				return errors.Join(failures, err)
			}
			continue
		}
		if prepared.moreState {
			prepared, err = a.refresh(ctx, pending)
			if err != nil {
				return errors.Join(failures, err)
			}
			continue
		}
		var stale []assemblyWork
		var staleFailure error
		a.manager.mu.Lock()
		for _, target := range outcome.Targets {
			for _, work := range pending {
				if target.ID != dispatchRef(work.dispatch) {
					continue
				}
				if target.Failure != nil {
					if target.Failure.Code == protocol.FailureStale {
						stale = append(stale, work)
						staleFailure = errors.Join(staleFailure, target.Failure)
					} else {
						failures = errors.Join(failures, target.Failure)
					}
					continue
				}
				dispatch := a.manager.dispatches[work.dispatch]
				dispatch.State = dispatchAcknowledged
				a.manager.dispatches[work.dispatch] = dispatch
			}
		}
		a.manager.mu.Unlock()
		if len(stale) == 0 {
			return failures
		}
		encoded, err := protocol.MarshalCanonical(outcome.Progress)
		if err != nil {
			return errors.Join(failures, err)
		}
		if string(encoded) == previousStale {
			return errors.Join(failures, staleFailure)
		}
		previousStale = string(encoded)
		// Already accepted operations are acknowledged above. Refresh only the
		// stale work using normal-response cursors; never query a remote getter.
		prepared, err = a.refresh(ctx, stale)
		if err != nil {
			return errors.Join(failures, err)
		}
	}
	return errors.Join(failures, errors.New("bounded catch-up work exhausted; retry pending dispatches from retained progress"))
}

func (a *DeliveryAssembly) refresh(ctx context.Context, work []assemblyWork) (PreparedDelivery, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return PreparedDelivery{}, errors.New("delivery assembly is closed")
	}
	batch, err := a.prepare(ctx, work)
	if err != nil {
		return PreparedDelivery{}, err
	}
	if len(batch) != 1 {
		return PreparedDelivery{}, errors.New("recipient refresh changed agent grouping")
	}
	return batch[0], batch[0].Failure
}

func (a *DeliveryAssembly) observe(ctx context.Context, route *agentRoute, sent protocol.AgentPackage, outcome protocol.DeliveryOutcome) error {
	// Validate reported common roots against locally retained branches before
	// updating the hint cache. Native roots remain opaque to this coordinator.
	logs := make(map[protocol.LogDomainID]protocol.Checkpoint)
	if outcome.State.Complete {
		for _, update := range sent.EvidenceLogs {
			logs[update.Domain] = update.Checkpoint
		}
	}
	for _, reported := range outcome.Progress.Logs {
		logs[reported.Domain] = reported.Checkpoint
	}
	a.manager.mu.Lock()
	for domain, checkpoint := range logs {
		tree := a.manager.trees[domain]
		if tree == nil || checkpoint.Size > tree.Size() {
			a.manager.mu.Unlock()
			return errors.New("agent reported unsupported log history")
		}
		expected, err := checkpointAt(tree, checkpoint.Size)
		if err != nil || expected != checkpoint {
			a.manager.mu.Unlock()
			return errors.New("agent reported a checkpoint outside the retained log branch")
		}
	}
	a.manager.mu.Unlock()
	for kind := range a.profiles {
		profile, err := a.manager.courier(kind)
		if err != nil {
			return err
		}
		feedback := protocol.DeliveryFeedback{Agent: route.id, Attempt: sent.Attempt, Outcome: cloneOutcome(outcome)}
		feedback.Outcome.Progress.Profiles = nil
		for _, update := range sent.ProfileUpdates {
			if update.From.ProvenanceType() == kind {
				feedback.Planned = append(feedback.Planned, update.Clone())
			}
		}
		for _, checkpoint := range outcome.Progress.Profiles {
			if checkpoint.ProvenanceType() == kind {
				feedback.Outcome.Progress.Profiles = append(feedback.Outcome.Progress.Profiles, checkpoint)
			}
		}
		if err := profile.ObserveDelivery(ctx, feedback); err != nil {
			return err
		}
	}
	route.cacheMu.Lock()
	defer route.cacheMu.Unlock()
	for domain, checkpoint := range logs {
		previous, known := route.checkpoints[domain]
		if !known || checkpoint.Size > previous.Size {
			route.checkpoints[domain] = checkpoint
		}
		if known && checkpoint.Size == previous.Size && checkpoint.Root != previous.Root {
			return errors.New("equal-size acknowledgement cache branch changed")
		}
	}
	route.version++
	return nil
}

func validateDeliveryOutcome(sent protocol.AgentPackage, outcome protocol.DeliveryOutcome) error {
	states, err := sent.StateScopes()
	if err != nil {
		return err
	}
	if sent.Attempt != outcome.Attempt {
		return errors.New("delivery response does not identify the sent attempt")
	}
	if outcome.State.Complete == (outcome.State.Failure != nil) {
		return errors.New("invalid state-phase outcome")
	}
	if err := outcome.State.Failure.Validate(); err != nil {
		return err
	}
	if len(outcome.Targets) > len(sent.Deliveries) || len(outcome.Progress.Logs) > len(sent.EvidenceLogs) || len(outcome.Progress.Profiles) > len(states) || len(outcome.State.Events) > len(sent.ProfileUpdates) {
		return errors.New("delivery response exceeds its requested scopes")
	}
	if outcome.State.Complete && (len(outcome.Targets) != len(sent.Deliveries) || len(outcome.State.Events) != len(sent.ProfileUpdates)) {
		return errors.New("completed state phase omitted operation outcomes")
	}
	if !outcome.State.Complete && len(outcome.Targets) > 0 {
		return errors.New("target outcomes precede required state completion")
	}
	for i, event := range outcome.State.Events {
		if event.Statement != sent.ProfileUpdates[i].Statement {
			return errors.New("state-event outcome does not match ordered plan")
		}
		if err := event.Failure.Validate(); err != nil {
			return err
		}
		if event.Failure != nil && event.Failure.Code != protocol.FailureRejected {
			return errors.New("state-event failure is not a semantic rejection")
		}
	}
	ids := make(map[protocol.DeliveryRef]struct{})
	for _, target := range outcome.Targets {
		if _, duplicate := ids[target.ID]; duplicate {
			return errors.New("duplicate target outcome")
		}
		ids[target.ID] = struct{}{}
		found := false
		for _, delivery := range sent.Deliveries {
			if delivery.ID == target.ID {
				found = true
				break
			}
		}
		if !found {
			return errors.New("target outcome belongs to another attempt")
		}
		if err := target.Failure.Validate(); err != nil {
			return err
		}
	}
	logs := make(map[protocol.LogDomainID]struct{})
	for _, reported := range outcome.Progress.Logs {
		if _, err := protocol.DecodeDigest(reported.Checkpoint.Root); err != nil {
			return errors.New("invalid reported log checkpoint encoding")
		}
		if _, duplicate := logs[reported.Domain]; duplicate {
			return errors.New("duplicate log cursor report")
		}
		logs[reported.Domain] = struct{}{}
		found := false
		for _, update := range sent.EvidenceLogs {
			if update.Domain == reported.Domain {
				found = true
				break
			}
		}
		if !found {
			return errors.New("unrequested log cursor report")
		}
	}
	profiles := make(map[protocol.ProfileStateID]struct{})
	for _, reported := range outcome.Progress.Profiles {
		if err := reported.Validate(); err != nil {
			return err
		}
		key := reported.StateID()
		if _, duplicate := profiles[key]; duplicate {
			return errors.New("duplicate profile cursor report")
		}
		profiles[key] = struct{}{}
		found := false
		for _, state := range states {
			if state == key {
				found = true
				break
			}
		}
		if !found {
			return errors.New("unrequested profile cursor report")
		}
	}
	return nil
}

func cloneOutcome(in protocol.DeliveryOutcome) protocol.DeliveryOutcome {
	out := in
	out.State.Events = slices.Clone(in.State.Events)
	out.Targets = slices.Clone(in.Targets)
	out.Progress.Logs = slices.Clone(in.Progress.Logs)
	out.Progress.Profiles = slices.Clone(in.Progress.Profiles)
	copyFailure := func(in *protocol.Failure) *protocol.Failure {
		if in == nil {
			return nil
		}
		copy := *in
		return &copy
	}
	out.State.Failure = copyFailure(in.State.Failure)
	for i := range out.State.Events {
		out.State.Events[i].Failure = copyFailure(out.State.Events[i].Failure)
	}
	for i := range out.Targets {
		out.Targets[i].Failure = copyFailure(out.Targets[i].Failure)
	}
	return out
}

func dispatchRef(id DispatchID) protocol.DeliveryRef {
	return protocol.DeliveryRef(fmt.Sprint(uint64(id)))
}
