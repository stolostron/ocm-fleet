/// One immediate rollout has already admitted one target for one generation.
/// Fleet can read the delivery report and the work item after a pod restart.
module delivery {
  const RetryAckFailure: bool
  const ResumeAccepted: bool

  type Report = Pending | AckFailed | Accepted | Delivered | CompletionFailed
  type Work = Due | RetryTimer | Parked | Retired
  type Addon = Down | Starting | Listening | AwaitingAck | Applying
  type State = {
    report: Report, work: Work, // Committed Fleet state for this obligation.
    addon: Addon,               // Volatile state of the in-process addon.
    // Target behavior for this run. Fleet learns outcomes only from reports.
    failuresLeft: int, targetResult: Report,
  }
  var state: State

  pure def terminal(r: Report): bool = r == Delivered or r == CompletionFailed
  action admitted(failures: int, result: Report): bool = all {
    terminal(result),
    state' = { report: Pending, work: Due, addon: Listening, failuresLeft: failures, targetResult: result },
  }
  action init = {
    nondet failures = 0.to(2).oneOf()
    nondet result = Set(Delivered, CompletionFailed).oneOf()
    admitted(failures, result)
  }

  /// Sending starts an addon attempt. Until a report commits, Fleet still
  /// owes a dispatch for this delivery if that attempt disappears.
  action send = all {
    state.report == Pending, state.work == Due, state.addon == Listening,
    state' = state.with("addon", AwaitingAck),
  }
  /// The worker may commit its retry deadline after the send returns and
  /// before the addon reports. A crash between send and this commit leaves
  /// the original work due. A racing report wakes the rollout in either case.
  action armAckDeadline = all {
    state.report == Pending, state.work == Due, state.addon == AwaitingAck,
    state' = state.with("work", RetryTimer),
  }
  action acknowledge = all {
    state.addon == AwaitingAck,
    {
      val woken = state.with("work", Due)
      state' = if (state.failuresLeft > 0)
        woken.with("report", AckFailed).with("addon", Listening).with("failuresLeft", state.failuresLeft - 1)
      else woken.with("report", Accepted).with("addon", Applying)
    },
  }
  /// The final report and wake commit together, even if the rollout has
  /// already parked. Both outcomes follow actual acceptance of the work.
  action complete = all {
    state.addon == Applying,
    state' = state.with("report", state.targetResult).with("work", Due).with("addon", Listening),
  }

  /// A rollout turn reads the last committed report. A definitive failed
  /// acknowledgement ends this attempt. Fleet still owes the logical delivery.
  action advance = all {
    state.addon != Down, state.work == Due, state.report != Pending,
    state' = match state.report {
      | AckFailed => if (RetryAckFailure) state.with("report", Pending).with("work", RetryTimer)
                     else state.with("work", Retired)
      | Accepted => state.with("work", Parked)
      | _ => state.with("work", Retired)
    },
  }
  action retryDeadline = all {
    state.work == RetryTimer, state' = state.with("work", Due),
  }

  /// Fleet and the addon share a pod. A crash loses every volatile attempt.
  /// On startup the addon can rediscover accepted work from Fleet's active
  /// delivery records while the rollout remains parked.
  action crash = all { state.addon != Down, state' = state.with("addon", Down) }
  action restart = all { state.addon == Down, state' = state.with("addon", Starting) }
  action startupScan = all {
    state.addon == Starting,
    state' = state.with("addon", if (ResumeAccepted and state.report == Accepted) Applying else Listening),
  }
  action step = any {
    send, armAckDeadline, acknowledge, complete, advance, retryDeadline,
    crash, restart, startupScan, state' = state,
  }

  val retiredOnlyOnResult = state.work == Retired implies state.report == state.targetResult
  val acceptedRecoverable = state.report == Accepted implies state.addon.in(Set(Applying, Down, Starting))
  val safety = and {
    retiredOnlyOnResult, acceptedRecoverable,
    (state.work == Parked) implies (state.report == Accepted),
    (state.work == RetryTimer) implies (state.report == Pending),
  }

  /// Recovery requires a pod that eventually stays up, advancing time, and
  /// fair execution of each enabled operation. The environment can reject
  /// acknowledgement at most twice and can report either final outcome.
  temporal fairService = and {
    send.weakFair(state), acknowledge.weakFair(state), complete.weakFair(state),
    advance.weakFair(state), retryDeadline.weakFair(state), startupScan.weakFair(state),
  }
  temporal progress = (eventually(always(state.addon != Down)) and fairService)
    implies eventually(state.work == Retired and state.report == state.targetResult)
}
