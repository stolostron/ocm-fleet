module scheduler_test {
  import scheduler(Keys = Set(0, 1), Workers = Set(0, 1), PreserveWake = true, AllowSupersede = true).* from "./scheduler"

  run reportBeforeParkTest =
    init.then(create(0)).then(claim(0, 0)).then(report(0))
      .then(returnTurn(0, NoDeadline))
      .expect(domain(0).phase == "waiting" and unseenReport(0) and claimable(0) and safety)
      .then(claim(0, 1)).then(returnTurn(1, NoDeadline))
      .expect(domain(0).phase == "finished" and domain(0).processedReport and workItem(0) == NoItem and safety)

  run takeoverBeforeStaleReturnTest =
    init.then(create(0)).then(claim(0, 0)).then(tick).then(claim(0, 1))
      .then(returnTurn(0, NoDeadline))
      .expect(workItem(0).token == attempt(1).token and domain(0).phase == "created")
      .then(returnTurn(1, NoDeadline)).expect(safety)

  run expiredHolderBeforeTakeoverTest =
    init.then(create(0)).then(claim(0, 0)).then(tick).expect(claimable(0))
      .then(returnTurn(0, Delay))
      .expect(domain(0).phase == "waiting" and workItem(0).due == Delay and safety)

  run reportBeforeFinishTest =
    init.then(create(0)).then(claim(0, 0)).then(returnTurn(0, Delay)).then(tick).then(tick)
      .then(claim(0, 0)).then(report(0)).then(returnTurn(0, NoDeadline))
      .expect(domain(0).phase == "finished" and unseenReport(0) and claimable(0) and safety)
      .then(claim(0, 1)).then(returnTurn(1, NoDeadline))
      .expect(domain(0).processedReport and workItem(0) == NoItem and safety)

  run abortAndLostHintTest =
    init.then(abort).expect(domain(0).phase == "absent" and workItem(0).revision == 0)
      .then(create(0)).expect(claimable(0) and workItem(0).token == 0)
      .then(claim(0, 1)).then(returnTurn(1, NoDeadline))
      .expect(domain(0).phase == "waiting" and safety)

  run lostWorkerAfterClaimTest =
    init.then(create(0)).then(claim(0, 0)).then(crash(0))
      .expect(not(claimable(0)))
      .then(tick).then(claim(0, 1)).then(returnTurn(1, NoDeadline))
      .expect(domain(0).phase == "waiting" and safety)

  run timedWaitSurvivesLossTest =
    init.then(create(0)).then(claim(0, 0)).then(returnTurn(0, Delay))
      .then(tick).expect(not(claimable(0)))
      .then(tick).then(claim(0, 1)).then(crash(1)).then(tick)
      .then(claim(0, 0)).then(returnTurn(0, NoDeadline))
      .expect(domain(0).phase == "finished" and safety)

  run waitingKeyReleasesCapacityTest =
    init.then(create(0)).then(claim(0, 0)).then(returnTurn(0, NoDeadline))
      .then(create(1)).then(report(1)).then(claim(1, 0)).then(returnTurn(0, NoDeadline))
      .expect(domain(1).phase == "finished" and domain(0).phase == "waiting")
      .then(report(0)).then(claim(0, 0)).then(returnTurn(0, NoDeadline))
      .expect(domain(0).phase == "finished" and safety)

  run staleClaimAfterRecreationTest =
    init.then(create(0)).then(claim(0, 0)).then(tick).then(report(0))
      .then(claim(0, 1)).then(returnTurn(1, NoDeadline))
      .then(create(0)).then(claim(0, 1)).expect(workItem(0).revision == attempt(0).revision)
      .then(returnTurn(0, NoDeadline))
      .expect(domain(0).phase == "created" and workItem(0).token == attempt(1).token and safety)
  run obsoleteReportAndHolderAfterSupersessionTest =
    init.then(create(0)).then(claim(0, 0)).then(supersede(0))
      .expect(workItem(0).token == attempt(0).token and workItem(0).due == 0)
      .then(reportForGeneration(0, 1)).expect(not(domain(0).reported))
      .then(tick).then(claim(0, 1)).then(returnTurn(0, NoDeadline))
      .expect(workItem(0).token == attempt(1).token and safety)
      .then(reportForGeneration(0, 2)).then(returnTurn(1, NoDeadline))
      .then(claim(0, 0)).then(returnTurn(0, NoDeadline))
      .expect(domain(0).phase == "finished" and domain(0).generation == 2 and safety)

  run newGenerationAfterCompletionTest =
    init.then(create(0)).then(report(0)).then(claim(0, 0)).then(returnTurn(0, NoDeadline))
      .then(supersede(0)).then(reportForGeneration(0, 1))
      .expect(workItem(0).due == 0 and not(domain(0).reported) and safety)

}
