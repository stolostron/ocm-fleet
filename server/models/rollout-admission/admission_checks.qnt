module complete_all {
  import admission(CompleteAll = true, RequireCanary = true).* from "./admission"

  run onlyTheCanaryOpensProductionTest =
    start(true).then(advance).then(report(Development, 1)).then(tick).then(tick).then(advance)
      .expect(success(Development, 1) and not(admitted(FollowOn, 1)) and safety)
      .then(report(Canary, 1)).then(advance).then(tick).then(hint).then(advance)
      .expect(not(admitted(FollowOn, 1)))
      .then(restart).then(report(Canary, 1)).then(tick).then(advance)
      .expect(admitted(FollowOn, 1) and safety)

  run interruptedSoakTest =
    start(true).then(advance).then(report(Canary, 1)).then(tick).then(loseCanaryHealth)
      .then(tick).then(advance).expect(not(admitted(FollowOn, 1)))
      .then(report(Canary, 1)).then(tick).then(advance).expect(not(admitted(FollowOn, 1)))
      .then(tick).then(advance).expect(admitted(FollowOn, 1) and not(success(Development, 1)) and safety)

  run finishExecutingGenerationFirstTest =
    start(true).then(advance).then(changeTemplate).then(advance)
      .then(report(Development, 1)).then(report(Canary, 1)).then(tick).then(tick).then(advance)
      .expect(state.fulfillment.desired == 2 and admitted(FollowOn, 1) and state.fulfillment.observed.generation == 0)
      .then(report(FollowOn, 1)).then(advance)
      .expect(state.fulfillment.observed.generation == 1 and state.fulfillment.executing == 1)
      .then(advance).then(advance)
      .expect(state.fulfillment.executing == 2 and not(admitted(FollowOn, 2)) and safety)

  run placementExpandsAfterConvergenceTest =
    start(false).then(advance).then(report(Development, 1)).then(report(Canary, 1)).then(advance)
      .expect(converged and not(state.wakeOwed))
      .then(tick).then(tick).then(expandPlacement).expect(not(converged) and state.wakeOwed)
      .then(advance).expect(admitted(FollowOn, 1) and state.fulfillment.desired == 1)
      .then(report(FollowOn, 1)).expect(not(converged) and state.wakeOwed)
      .then(advance).expect(converged and safety)

  run lateReportAfterDeletionTest =
    start(true).then(advance).then(retire).then(report(Canary, 1)).then(tick).then(tick)
      .expect(success(Canary, 1) and not(state.fulfillment.live) and not(state.wakeOwed) and safety)
}

module restart_at_boundary {
  import admission(CompleteAll = false, RequireCanary = true).* from "./admission"

  run oldSuccessCannotOpenNewGateTest =
    start(true).then(advance).then(changeTemplate).then(report(Development, 1)).then(advance)
      .expect(state.fulfillment.executing == 1)
      .then(report(Canary, 1)).then(tick).then(tick).then(advance)
      .expect(state.fulfillment.executing == 2 and state.fulfillment.observed.generation == 0 and not(admitted(FollowOn, 1)))
      .then(advance).then(report(Canary, 1)).then(hint).then(advance)
      .expect(not(success(Canary, 2)) and not(admitted(FollowOn, 2)) and safety)
}

module any_placement_opens_gate {
  import admission(CompleteAll = true, RequireCanary = false).* from "./admission"

  run developmentReleasesProductionTest =
    start(true).then(advance).then(report(Development, 1)).then(tick).then(tick).then(advance)
      .expect(admitted(FollowOn, 1) and not(success(Canary, 1)) and not(safety))
}
