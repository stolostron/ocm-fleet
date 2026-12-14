module recoverable_delivery {
  import delivery(RetryAckFailure = true, ResumeAccepted = true).* from "./delivery"

  run twoFailedAcksThenSuccessTest =
    admitted(2, Delivered).then(send).then(armAckDeadline).then(acknowledge).then(advance)
      .expect(state.work == RetryTimer and safety)
      .then(crash).then(retryDeadline).then(restart).then(startupScan)
      .then(send).then(acknowledge).then(advance).then(retryDeadline)
      .then(send).then(acknowledge).then(advance)
      .expect(state.report == Accepted and state.work == Parked)
      .then(complete).then(advance)
      .expect(state.report == Delivered and state.work == Retired and safety)

  run resumeParkedDeliveryTest =
    admitted(0, Delivered).then(send).then(armAckDeadline).then(acknowledge).then(advance).then(crash)
      .expect(state.report == Accepted and state.work == Parked)
      .then(restart).then(startupScan)
      .expect(state.addon == Applying and state.work == Parked and safety)
      .then(complete).then(advance).expect(state.work == Retired and safety)

  run crashBeforeAckTest =
    admitted(0, CompletionFailed).then(send).then(armAckDeadline).then(crash).then(restart).then(startupScan)
      .expect(state.report == Pending and state.work == RetryTimer and state.addon == Listening)
      .then(retryDeadline).then(send).then(acknowledge).then(complete)
      .then(crash).then(restart).then(advance)
      .expect(state.report == CompletionFailed and state.work == Retired and safety)
}

module retire_on_ack_failure {
  import delivery(RetryAckFailure = false, ResumeAccepted = true).* from "./delivery"

  run prematureRetirementTest =
    admitted(2, Delivered).then(send).then(acknowledge).then(advance)
      .expect(state.report == AckFailed and state.work == Retired and not(retiredOnlyOnResult))
}

module skip_accepted_on_startup {
  import delivery(RetryAckFailure = true, ResumeAccepted = false).* from "./delivery"

  run strandedAcceptedDeliveryTest =
    admitted(0, Delivered).then(send).then(acknowledge).then(advance).then(crash).then(restart).then(startupScan)
      .expect(state.work == Parked and state.report == Accepted and state.addon == Listening and not(acceptedRecoverable))
}
