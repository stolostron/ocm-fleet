/// One Fulfillment owns admission for an immediate development placement and
/// a progressive production placement with a canary and a follow-on group.
module admission {
  const CompleteAll: bool
  const RequireCanary: bool

  type Target = Development | Canary | FollowOn
  pure val Targets = Set(Development, Canary, FollowOn)
  pure val Soak = 2

  // A generation of zero means no delivery has been admitted for this target.
  // healthyTicks is -1 until success, then elapsed time since that observation,
  // saturated at Soak. This represents a durable condition transition time.
  type Delivery = { generation: int, healthyTicks: int }
  pure def pending(g: int): Delivery = { generation: g, healthyTicks: -1 }
  // With just one possible placement expansion, one bit identifies its revision.
  type Completion = { generation: int, includesFollow: bool }
  type Fulfillment = { live: bool, desired: int, executing: int, observed: Completion }
  type State = {
    fulfillment: Fulfillment, deliveries: Target -> Delivery, followSelected: bool,
    wakeOwed: bool,    // A durable reason to revisit this Fulfillment.
    lostHealth: bool,  // Bound the environment to one canary health regression.
    badDecision: bool, // Witness sampled at commit. Decisions never read it.
  }
  var state: State

  action start(withFollow: bool): bool = state' = {
    fulfillment: { live: true, desired: 1, executing: 1, observed: { generation: 0, includesFollow: false } },
    deliveries: Targets.mapBy(_ => pending(0)), followSelected: withFollow,
    wakeOwed: true, lostHealth: false, badDecision: false,
  }
  action init = any { start(false), start(true) }

  val selected = if (state.followSelected) Targets else Set(Development, Canary)
  val executingInputs = { generation: state.fulfillment.executing, includesFollow: state.followSelected }
  def admitted(t: Target, g: int): bool = state.deliveries.get(t).generation == g
  def success(t: Target, g: int): bool = admitted(t, g) and state.deliveries.get(t).healthyTicks >= 0
  def soaked(t: Target, g: int): bool = admitted(t, g) and state.deliveries.get(t).healthyTicks == Soak
  val allSucceeded = selected.forall(t => success(t, state.fulfillment.executing))
  val betweenBatches = Targets.forall(t =>
    admitted(t, state.fulfillment.executing) implies success(t, state.fulfillment.executing))

  /// Only a Fulfillment turn can issue deliveries, switch executions, or publish
  /// completion. The decision reads current inputs and all its writes commit together.
  def decision: State = {
    val fulfillment = state.fulfillment
    val g = fulfillment.executing
    val newer = fulfillment.desired > g
    val canSwitch = if (CompleteAll) fulfillment.observed == executingInputs and allSucceeded else betweenBatches
    val parked = state.with("wakeOwed", false)
    if (newer and canSwitch)
      state.with("fulfillment", fulfillment.with("executing", fulfillment.desired)).with("wakeOwed", true)
    else if (newer and not(CompleteAll))
      parked
    else if (allSucceeded)
      parked.with("fulfillment", fulfillment.with("observed", executingInputs)).with("wakeOwed", newer)
    else {
      val gateOpen = if (RequireCanary) soaked(Canary, g) else Targets.exists(t => soaked(t, g))
      val admissions = selected.filter(t => not(admitted(t, g)) and (t != FollowOn or gateOpen))
      parked.with("deliveries", Targets.mapBy(t => if (t.in(admissions)) pending(g) else state.deliveries.get(t)))
    }
  }

  action advance = all {
    state.fulfillment.live, state.wakeOwed,
    {
      val g = state.fulfillment.executing
      val after = decision
      val issuedFollow = not(admitted(FollowOn, g)) and after.deliveries.get(FollowOn).generation == g
      val premature = issuedFollow and not(soaked(Canary, g))
      val wrongCompletion = after.fulfillment.observed != state.fulfillment.observed and
        (after.fulfillment.observed != executingInputs or not(allSucceeded))
      val wrongSwitch = after.fulfillment.executing != g and
        (if (CompleteAll) state.fulfillment.observed != executingInputs or not(allSucceeded) else not(betweenBatches))
      state' = after.with("badDecision", state.badDecision or premature or wrongCompletion or wrongSwitch)
    },
  }

  /// A report writes only the matching Delivery and an owed wake. A late report
  /// can still record an issued delivery's outcome after the parent is retired.
  action report(t: Target, g: int): bool = {
    val d = state.deliveries.get(t)
    state' = if (g > 0 and admitted(t, g) and d.healthyTicks < 0)
      state.with("deliveries", state.deliveries.set(t, d.with("healthyTicks", 0)))
        .with("wakeOwed", state.wakeOwed or (state.fulfillment.live and state.fulfillment.executing == g))
    else state
  }
  action loseCanaryHealth = all {
    state.fulfillment.live, not(state.lostHealth), success(Canary, state.fulfillment.executing),
    state' = state.with("deliveries", state.deliveries.set(Canary, pending(state.fulfillment.executing)))
      .with("lostHealth", true).with("wakeOwed", true),
  }
  action tick = {
    val deliveries = Targets.mapBy(t => {
      val d = state.deliveries.get(t)
      if (d.healthyTicks >= 0 and d.healthyTicks < Soak) d.with("healthyTicks", d.healthyTicks + 1) else d
    })
    val g = state.fulfillment.executing
    val soakEnds = admitted(Canary, g) and state.deliveries.get(Canary).healthyTicks == Soak - 1
    val timerDue = state.fulfillment.live and state.followSelected and not(admitted(FollowOn, g)) and soakEnds
    state' = state.with("deliveries", deliveries).with("wakeOwed", state.wakeOwed or timerDue)
  }

  action changeTemplate = all {
    state.fulfillment.live, state.fulfillment.desired == 1,
    state' = state.with("fulfillment", state.fulfillment.with("desired", 2)).with("wakeOwed", true),
  }
  action expandPlacement = all {
    state.fulfillment.live, not(state.followSelected),
    state' = state.with("followSelected", true).with("wakeOwed", true),
  }
  action retire = all {
    state.fulfillment.live,
    state' = state.with("fulfillment", state.fulfillment.with("live", false)).with("wakeOwed", false),
  }
  action hint = all { state.fulfillment.live, state' = state.with("wakeOwed", true) }
  // Restart drops volatile execution. Every input to advance is durable.
  action restart = state' = state
  action step = {
    nondet t = Targets.oneOf()
    nondet g = Set(1, 2).oneOf()
    any { advance, report(t, g), loseCanaryHealth, tick, changeTemplate, expandPlacement, retire, hint, restart }
  }

  val safety = and {
    not(state.badDecision),
    state.fulfillment.observed.generation <= state.fulfillment.executing,
    state.fulfillment.executing <= state.fulfillment.desired,
    Targets.forall(t => state.deliveries.get(t).generation <= state.fulfillment.executing),
    state.deliveries.get(FollowOn).generation > 0 implies state.followSelected,
    not(state.fulfillment.live) implies not(state.wakeOwed),
  }
  val converged = state.fulfillment.executing == state.fulfillment.desired and
    state.fulfillment.observed == executingInputs and allSucceeded

  /// An eligible production target can be admitted even if Development never reports.
  /// Whole-fulfillment convergence additionally assumes responsive targets.
  val eligibleFollow = and {
    state.fulfillment.live, state.followSelected,
    CompleteAll or state.fulfillment.desired == state.fulfillment.executing,
    not(admitted(FollowOn, state.fulfillment.executing)), soaked(Canary, state.fulfillment.executing),
  }
  temporal progress = and {
    advance.weakFair(state) implies (eligibleFollow leadsTo not(eligibleFollow)),
    (advance.weakFair(state) and tick.weakFair(state) and
      Targets.forall(t => report(t, state.deliveries.get(t).generation).weakFair(state)))
      implies eventually(always(not(state.fulfillment.live) or converged)),
  }
}
