/// Explore contending keys and overlapping claims, including row re-creation.
module shared_scheduler {
  import scheduler(Keys = Set(0, 1), Workers = Set(0, 1), PreserveWake = true, AllowSupersede = false).* from "./scheduler"
}

/// The minimum shared capacity. Both keys can keep creating new obligations.
module shared_worker {
  import scheduler(Keys = Set(0, 1), Workers = Set(0), PreserveWake = true, AllowSupersede = false).* from "./scheduler"
}

/// Check generation supersession with two holders and one key.
module superseding_scheduler {
  import scheduler(Keys = Set(0), Workers = Set(0, 1), PreserveWake = true, AllowSupersede = true).* from "./scheduler"
}

/// Negative control. A report can race a worker that still owns its claim.
module lost_concurrent_wake {
  import scheduler(Keys = Set(0), Workers = Set(0), PreserveWake = false, AllowSupersede = false).* from "./scheduler"

  run lostWakeTest =
    init.then(create(0)).then(claim(0, 0)).then(report(0)).then(returnTurn(0, NoDeadline))
      .expect(domain(0).reported and workItem(0).due == NoDeadline and not(obligationsRecoverable))
}
