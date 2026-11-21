/// One stable Rollout serves an immediate development placement and a progressive
/// production placement. A worker can pause between observing and committing.
module admission {
  const CompleteAll: bool
  const RequireCanary: bool
  const PreserveWake: bool

  type Target = Development | Canary | FollowOn
  pure val Targets = Set(Development, Canary, FollowOn)
  pure val Soak = 2
  // Initial wake, one successful report per target per generation, a template
  // edit, a placement edit, a regression and recovery, and up to three soak ends.
  pure val MaxRevision = 1 + 2 * Targets.size() + 2 + 2 + 3

  // Generation zero means unadmitted. Healthy ticks represent elapsed time since
  // a persisted condition transition, saturated at Soak; -1 means unhealthy.
  type Delivery = { generation: int, healthyTicks: int }
  pure def pending(g: int): Delivery = { generation: g, healthyTicks: -1 }
  // One placement expansion is possible without changing the template.
  type Coverage = { generation: int, includesFollow: bool }
  type Fulfillment = { desired: int, followSelected: bool }
  type Rollout = { live: bool, executing: int, observed: Coverage, processed: int }
  // Evidence sets contain only deliveries belonging to this execution.
  type Sample = {
    revision: int, desired: int, coverage: Coverage,
    admitted: Set[Target], succeeded: Set[Target], soaked: Set[Target],
  }
  pure val NoSample = {
    revision: 0, desired: 0, coverage: { generation: 0, includesFollow: false },
    admitted: Set(), succeeded: Set(), soaked: Set(),
  }
  type State = {
    fulfillment: Fulfillment, rollout: Rollout, deliveries: Target -> Delivery,
    revision: int, wakeOwed: bool, sample: Sample,
    lostHealth: bool,  // Bound the environment to one canary regression.
    badDecision: bool, // Safety witness. Decisions never read it.
  }
  var state: State

  action start(withFollow: bool): bool = state' = {
    fulfillment: { desired: 1, followSelected: withFollow },
    rollout: { live: true, executing: 1, observed: NoSample.coverage, processed: 0 },
    deliveries: Targets.mapBy(_ => pending(0)),
    revision: 1, wakeOwed: true, sample: NoSample, lostHealth: false, badDecision: false,
  }
  action init = any { start(false), start(true) }

  pure def selected(c: Coverage): Set[Target] = if (c.includesFollow) Targets else Set(Development, Canary)
  val executingInputs = { generation: state.rollout.executing, includesFollow: state.fulfillment.followSelected }
  def admitted(t: Target, g: int): bool = state.deliveries.get(t).generation == g
  def success(t: Target, g: int): bool = admitted(t, g) and state.deliveries.get(t).healthyTicks >= 0
  def soaked(t: Target, g: int): bool = admitted(t, g) and state.deliveries.get(t).healthyTicks == Soak
  val allSucceeded = selected(executingInputs).forall(t => success(t, state.rollout.executing))

  action observe = all {
    state.rollout.live, state.wakeOwed, state.sample == NoSample,
    {
      val g = state.rollout.executing
      state' = state.with("sample", {
        revision: state.revision, desired: state.fulfillment.desired, coverage: executingInputs,
        admitted: Targets.filter(t => admitted(t, g)), succeeded: Targets.filter(t => success(t, g)),
        soaked: Targets.filter(t => soaked(t, g)),
      })
    },
  }

  type Decision = SwitchTo(int) | Complete(Coverage) | Admit(Set[Target]) | Park
  def decide(s: Sample): Decision = {
    val newer = s.desired > s.coverage.generation
    val finished = selected(s.coverage).subseteq(s.succeeded)
    val canSwitch = if (CompleteAll) state.rollout.observed == s.coverage and finished
                    else s.admitted.subseteq(s.succeeded)
    if (newer and canSwitch) SwitchTo(s.desired)
    else if (newer and not(CompleteAll)) Park
    else if (finished) Complete(s.coverage)
    else {
      val gateOpen = if (RequireCanary) s.soaked.contains(Canary) else s.soaked.size() > 0
      val missing = selected(s.coverage).exclude(s.admitted)
      Admit(if (gateOpen) missing else missing.exclude(Set(FollowOn)))
    }
  }

  /// Apply only the Rollout's decision and new admissions to the latest state.
  /// Reports and edits made after observation survive, together with their wake.
  action commit = all {
    state.rollout.live, state.sample != NoSample,
    {
      val s = state.sample
      val r = state.rollout.with("processed", s.revision)
      val base = state.with("rollout", r).with("sample", NoSample)
        .with("wakeOwed", PreserveWake and state.revision > s.revision)
      val after = match decide(s) {
        | SwitchTo(g) => base.with("rollout", r.with("executing", g)).with("wakeOwed", true)
        | Complete(c) => base.with("rollout", r.with("observed", c))
            .with("wakeOwed", base.wakeOwed or s.desired > c.generation)
        | Admit(batch) => base.with("deliveries", Targets.mapBy(t =>
            if (batch.contains(t)) pending(s.coverage.generation) else state.deliveries.get(t)))
        | Park => base
      }
      val g = s.coverage.generation
      val issued = after.deliveries.get(FollowOn).generation == g and not(admitted(FollowOn, g))
      val completed = after.rollout.observed != r.observed
      val switched = after.rollout.executing != r.executing
      val incomplete = not(selected(s.coverage).subseteq(s.succeeded))
      val unsafeSwitch = if (CompleteAll) r.observed != s.coverage or incomplete
                         else not(s.admitted.subseteq(s.succeeded))
      state' = after.with("badDecision", or {
        state.badDecision, issued and not(s.soaked.contains(Canary)),
        completed and (after.rollout.observed != s.coverage or incomplete),
        switched and (after.rollout.executing != s.desired or unsafeSwitch),
      })
    },
  }
  // Convenience for scenarios with no intervening environmental action.
  run advance = observe.then(commit)

  /// Each committed relevant input advances the wake sequence, even mid-turn.
  pure def wake(s: State): State = s.with("wakeOwed", true).with("revision", s.revision + 1)
  action report(t: Target, g: int): bool = {
    val d = state.deliveries.get(t)
    state' = if (g > 0 and admitted(t, g) and d.healthyTicks < 0) {
      val reported = state.with("deliveries", state.deliveries.set(t, d.with("healthyTicks", 0)))
      if (state.rollout.live and state.rollout.executing == g) wake(reported) else reported
    } else state
  }
  action loseCanaryHealth = all {
    state.rollout.live, not(state.lostHealth), success(Canary, state.rollout.executing),
    state' = wake(state.with("deliveries", state.deliveries.set(Canary, pending(state.rollout.executing)))
      .with("lostHealth", true)),
  }
  action tick = {
    val deliveries = Targets.mapBy(t => {
      val d = state.deliveries.get(t)
      if (d.healthyTicks >= 0 and d.healthyTicks < Soak) d.with("healthyTicks", d.healthyTicks + 1) else d
    })
    val g = state.rollout.executing
    val soakEnds = admitted(Canary, g) and state.deliveries.get(Canary).healthyTicks == Soak - 1
    val timerDue = state.rollout.live and state.fulfillment.followSelected and not(admitted(FollowOn, g)) and soakEnds
    val elapsed = state.with("deliveries", deliveries)
    state' = if (timerDue) wake(elapsed) else elapsed
  }
  action changeTemplate = all {
    state.rollout.live, state.fulfillment.desired == 1,
    state' = wake(state.with("fulfillment", state.fulfillment.with("desired", 2))),
  }
  action expandPlacement = all {
    state.rollout.live, not(state.fulfillment.followSelected),
    state' = wake(state.with("fulfillment", state.fulfillment.with("followSelected", true))),
  }
  action retire = all {
    state.rollout.live,
    state' = state.with("rollout", state.rollout.with("live", false)).with("sample", NoSample).with("wakeOwed", false),
  }
  // A hint has no new durable input. A restart drops only the uncommitted read.
  action hint = all { state.rollout.live, state' = state.with("wakeOwed", true) }
  action restart = state' = state.with("sample", NoSample)
  action step = {
    nondet t = Targets.oneOf()
    nondet g = Set(1, 2).oneOf()
    any { observe, commit, report(t, g), loseCanaryHealth, tick, changeTemplate, expandPlacement, retire, hint, restart }
  }

  val safety = and {
    not(state.badDecision),
    state.rollout.observed.generation <= state.rollout.executing,
    state.rollout.executing <= state.fulfillment.desired,
    state.rollout.processed <= state.revision,
    state.revision <= MaxRevision,
    Targets.forall(t => state.deliveries.get(t).generation <= state.rollout.executing),
    state.deliveries.get(FollowOn).generation > 0 implies state.fulfillment.followSelected,
    not(state.rollout.live) implies (not(state.wakeOwed) and state.sample == NoSample),
  }
  val caughtUp = not(state.rollout.live) or state.rollout.processed == state.revision
  val converged = state.rollout.executing == state.fulfillment.desired and
    state.rollout.observed == executingInputs and allSucceeded
  val eligibleFollow = and {
    state.rollout.live, state.fulfillment.followSelected,
    CompleteAll or state.fulfillment.desired == state.rollout.executing,
    not(admitted(FollowOn, state.rollout.executing)), soaked(Canary, state.rollout.executing),
  }
  // Restarts may interrupt a prepared turn. An attempt that can repeatedly
  // commit eventually gets CPU time to finish. No report has to arrive.
  temporal fairService = observe.weakFair(state) and commit.strongFair(state)
  // Each committed input gets considered, possibly alongside a later input.
  // Retirement ends the obligation. Neither new reports nor healthy targets
  // are fairness assumptions for this property.
  temporal catchUp = fairService implies 1.to(MaxRevision).forall(r =>
    (state.rollout.live and state.revision >= r)
      leadsTo (not(state.rollout.live) or state.rollout.processed >= r))
  temporal progress = and {
    catchUp,
    fairService implies (eligibleFollow leadsTo not(eligibleFollow)),
    (fairService and tick.weakFair(state) and
      Targets.forall(t => report(t, state.rollout.executing).weakFair(state)))
      implies eventually(always(not(state.rollout.live) or converged)),
  }
}
