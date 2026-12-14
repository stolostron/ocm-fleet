/// One pod, two worker slots. Transport for Stalled never returns. Transport
/// for Responsive returns normally. Both use the scheduler's actual claims.
module dispatch_capacity {
  import scheduler(Keys = Set(0, 1), Workers = Set(0, 1), PreserveWake = true, AllowSupersede = false).* from "./scheduler"

  pure val Stalled = 0
  pure val Responsive = 1
  type LocalAdmission = OnePerKey | AllowDuplicates

  /// Apply local admission while selecting a row, so an ineligible first row
  /// cannot prevent the scan from finding the next due key.
  def localWorkers(k: int): Set[int] = Workers.filter(w => attempt(w).key == k)
  def selectable(k: int, policy: LocalAdmission): bool =
    claimable(k) and (policy == AllowDuplicates or localWorkers(k) == Set())
  action dispatch(k: int, w: int, policy: LocalAdmission): bool = all {
    selectable(k, policy), claim(k, w),
  }
  action scan(k: int, policy: LocalAdmission): bool = {
    nondet w = Workers.oneOf()
    dispatch(k, w, policy)
  }

  /// Lease expiry changes the durable row. Only return or process loss frees
  /// a slot. There is deliberately no return action for Stalled.
  action responsiveReturn(w: int): bool = all {
    attempt(w).key == Responsive, returnTurn(w, NoDeadline),
  }
  action restartPool = state' = state.with("attempts", Workers.mapBy(_ => Idle))

  action capacityStep(policy: LocalAdmission): bool = {
    nondet k = Keys.oneOf()
    nondet w = Workers.oneOf()
    any {
      all { domain(k) == Absent, create(k) },
      report(Responsive), scan(k, policy), responsiveReturn(w), restartPool, tick, abort,
    }
  }

  /// Fair selection applies only when an eligible key can get a slot.
  /// Execution fairness applies only to a call that can actually return.
  temporal fairDispatch(policy: LocalAdmission): bool = and {
    tick.weakFair(state),
    Keys.forall(k => scan(k, policy).strongFair(state)),
    Workers.forall(w => responsiveReturn(w).strongFair(state)),
  }
  temporal independentProgress(policy: LocalAdmission): bool = fairDispatch(policy) implies and {
    (domain(Responsive).phase == "created") leadsTo (domain(Responsive).phase != "created"),
    (active(Responsive) and domain(Responsive).reported) leadsTo (domain(Responsive).phase == "finished"),
  }
  action isolatedStep = capacityStep(OnePerKey)
  val isolatedSafety = safety and Keys.forall(k => localWorkers(k).size() <= 1)
  temporal isolatedProgress = independentProgress(OnePerKey)
  action duplicateStep = capacityStep(AllowDuplicates)
  temporal duplicateProgress = independentProgress(AllowDuplicates)

  run expiredBlockedClaimTest =
    init.then(create(Stalled)).then(dispatch(Stalled, 0, OnePerKey)).then(tick)
      .expect(claimable(Stalled) and not(selectable(Stalled, OnePerKey)))
      .then(create(Responsive)).then(report(Responsive))
      .then(dispatch(Responsive, 1, OnePerKey)).then(responsiveReturn(1))
      .expect(domain(Responsive).phase == "finished" and attempt(0).key == Stalled and isolatedSafety)

  run recoverBlockedClaimAfterRestartTest =
    init.then(create(Stalled)).then(dispatch(Stalled, 0, OnePerKey)).then(restartPool)
      .expect(not(claimable(Stalled)))
      .then(tick).then(dispatch(Stalled, 1, OnePerKey))
      .expect(attempt(1).key == Stalled and isolatedSafety)

  run blockedPoolTest =
    init.then(create(Stalled)).then(dispatch(Stalled, 0, AllowDuplicates)).then(tick).then(dispatch(Stalled, 1, AllowDuplicates))
      .then(create(Responsive)).then(report(Responsive))
      .expect(Workers.forall(w => attempt(w).key == Stalled) and claimable(Responsive) and safety)
}
