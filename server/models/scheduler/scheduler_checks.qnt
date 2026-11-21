/// Explore contending keys and overlapping claims, including row re-creation.
module shared_scheduler {
  import scheduler(Keys = Set(0, 1), Workers = Set(0, 1), CheckRevision = true, AllowSupersede = false).* from "./scheduler"
}

/// The minimum shared capacity. Both keys can keep creating new obligations.
module shared_worker {
  import scheduler(Keys = Set(0, 1), Workers = Set(0), CheckRevision = true, AllowSupersede = false).* from "./scheduler"
}

/// Check generation supersession with two holders and one key.
module superseding_scheduler {
  import scheduler(Keys = Set(0), Workers = Set(0, 1), CheckRevision = true, AllowSupersede = true).* from "./scheduler"
}

/// Negative control. A report can race a worker that still owns its claim.
module missing_revision_fence {
  import scheduler(Keys = Set(0), Workers = Set(0), CheckRevision = false, AllowSupersede = false).* from "./scheduler"

  run lostWakeTest =
    init.then(createClaimed(0, 0)).then(report(0)).then(returnTurn(0, NoDeadline))
      .expect(domain(0).reported and workItem(0).due == NoDeadline and not(obligationsRecoverable))
}
