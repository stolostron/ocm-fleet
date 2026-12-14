module complete_all {
  import admission(CompleteAll = true, RequireCanary = true, PreserveWake = true).* from "./admission"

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

  run regressionBetweenObservationAndAdmissionTest =
    start(true).then(advance).then(report(Canary, 1)).then(tick).then(tick)
      .then(observe).then(loseCanaryHealth).then(commit)
      .expect(admitted(FollowOn, 1) and not(success(Canary, 1)) and state.wakeOwed and not(caughtUp) and safety)
      .then(observe).expect(not(state.sample.soaked.contains(Canary))).then(commit)
      .expect(caughtUp and not(converged) and not(state.wakeOwed))

  run regressionAfterAdmissionTest =
    start(true).then(advance).then(report(Canary, 1)).then(tick).then(tick)
      .then(advance).then(loseCanaryHealth).expect(admitted(FollowOn, 1) and not(caughtUp))
      .then(advance).expect(caughtUp and not(converged) and safety)

  run placementExpansionDuringCompletionTest =
    start(false).then(advance).then(report(Development, 1)).then(report(Canary, 1))
      .then(observe).then(expandPlacement).then(commit)
      .expect(not(state.rollout.observed.includesFollow) and state.wakeOwed and not(caughtUp))
      .then(tick).then(tick).then(advance).expect(admitted(FollowOn, 1) and caughtUp and safety)

  run restartDropsReadAndCoalescesReportsTest =
    start(true).then(advance).then(report(Canary, 1)).then(tick).then(tick)
      .then(observe).then(loseCanaryHealth).then(report(Development, 1)).then(restart)
      .expect(state.sample == NoSample and state.wakeOwed and not(caughtUp))
      .then(advance).expect(caughtUp and not(admitted(FollowOn, 1)) and safety)

  run finishExecutingGenerationFirstTest =
    start(true).then(advance).then(changeTemplate).then(advance)
      .then(report(Development, 1)).then(report(Canary, 1)).then(tick).then(tick).then(advance)
      .expect(state.fulfillment.desired == 2 and admitted(FollowOn, 1) and state.rollout.observed.generation == 0)
      .then(report(FollowOn, 1)).then(advance)
      .expect(state.rollout.observed.generation == 1 and state.rollout.executing == 1)
      .then(advance).then(advance)
      .expect(state.rollout.executing == 2 and not(admitted(FollowOn, 2)) and safety)

  run placementExpandsAfterConvergenceTest =
    start(false).then(advance).then(report(Development, 1)).then(report(Canary, 1)).then(advance)
      .expect(converged and not(state.wakeOwed))
      .then(tick).then(tick).then(expandPlacement).expect(not(converged) and state.wakeOwed)
      .then(advance).expect(admitted(FollowOn, 1) and state.fulfillment.desired == 1)
      .then(report(FollowOn, 1)).expect(not(converged) and state.wakeOwed)
      .then(advance).expect(converged and safety)

  run lateReportAfterDeletionTest =
    start(true).then(advance).then(report(Development, 1)).then(observe).then(retire).then(report(Canary, 1)).then(tick).then(tick)
      .expect(success(Canary, 1) and state.sample == NoSample and not(state.rollout.live) and not(state.wakeOwed) and safety)
}

module restart_at_boundary {
  import admission(CompleteAll = false, RequireCanary = true, PreserveWake = true).* from "./admission"

  run editBetweenObservationAndAdmissionTest =
    start(true).then(advance).then(report(Canary, 1)).then(tick).then(tick)
      .then(observe).then(changeTemplate).then(commit)
      .expect(admitted(FollowOn, 1) and state.fulfillment.desired == 2 and state.wakeOwed)
      .then(advance).expect(caughtUp and state.rollout.executing == 1)
      .then(report(Development, 1)).then(report(FollowOn, 1)).then(advance)
      .expect(state.rollout.executing == 2 and not(admitted(FollowOn, 2)) and safety)

  run oldSuccessCannotOpenNewGateTest =
    start(true).then(advance).then(changeTemplate).then(report(Development, 1)).then(advance)
      .expect(state.rollout.executing == 1)
      .then(report(Canary, 1)).then(tick).then(tick).then(advance)
      .expect(state.rollout.executing == 2 and state.rollout.observed.generation == 0 and not(admitted(FollowOn, 1)))
      .then(advance).then(report(Canary, 1)).then(hint).then(advance)
      .expect(not(success(Canary, 2)) and not(admitted(FollowOn, 2)) and safety)
}

module any_placement_opens_gate {
  import admission(CompleteAll = true, RequireCanary = false, PreserveWake = true).* from "./admission"

  run developmentReleasesProductionTest =
    start(true).then(advance).then(report(Development, 1)).then(tick).then(tick).then(advance)
      .expect(admitted(FollowOn, 1) and not(success(Canary, 1)) and not(safety))
}

/// Valid gate evidence still permits a lost wake if commit clears a newer revision.
module lost_admission_wake {
  import admission(CompleteAll = true, RequireCanary = true, PreserveWake = false).* from "./admission"

  run regressionStrandedTest =
    start(true).then(advance).then(report(Canary, 1)).then(tick).then(tick)
      .then(observe).then(loseCanaryHealth).then(commit)
      .expect(admitted(FollowOn, 1) and safety and not(caughtUp) and not(state.wakeOwed))
}
