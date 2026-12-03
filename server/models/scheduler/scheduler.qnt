/// A committed create needs one worker turn. That turn may wait for a report
/// indefinitely or until a deadline. A report or elapsed deadline lets it finish.
module scheduler {
  const Keys: Set[int]
  const Workers: Set[int]
  const PreserveWake: bool
  const AllowSupersede: bool

  type Domain = { generation: int, phase: str, reported: bool, processedReport: bool, remaining: int }
  type Item = { revision: int, due: int, token: int, lease: int }
  type Attempt = { key: int, generation: int, revision: int, token: int, canFinish: bool, sawReport: bool }
  type State = {
    domains: int -> Domain,
    items: int -> Item,
    attempts: int -> Attempt,
    // Specification witness sampled at commit. The protocol never reads it.
    staleCommit: bool,
  }
  var state: State

  pure val NoDeadline = -1
  pure val Delay = 2
  pure val Absent = { generation: 0, phase: "absent", reported: false, processedReport: false, remaining: NoDeadline }
  pure val NoItem = { revision: 0, due: NoDeadline, token: 0, lease: 0 }
  pure val Idle = { key: -1, generation: 0, revision: 0, token: 0, canFinish: false, sawReport: false }

  def domain(k: int): Domain = state.domains.get(k)
  def workItem(k: int): Item = state.items.get(k)
  def attempt(w: int): Attempt = state.attempts.get(w)
  def active(k: int): bool = domain(k).phase.in(Set("created", "waiting"))
  pure def gateOpen(d: Domain): bool = d.reported or d.remaining == 0
  def unseenReport(k: int): bool = domain(k).reported and not(domain(k).processedReport)
  def needsTurn(k: int): bool = unseenReport(k) or (active(k) and (domain(k).phase == "created" or gateOpen(domain(k))))

  action init = state' = {
    domains: Keys.mapBy(_ => Absent),
    items: Keys.mapBy(_ => NoItem),
    attempts: Workers.mapBy(_ => Idle),
    staleCommit: false,
  }

  /// Domain and work writes share a transaction. An abort has no visible effects.
  def created(k: int): State = state
    .with("domains", state.domains.set(k, Absent.with("phase", "created").with("generation", 1)))
    .with("items", state.items.set(k, NoItem.with("revision", 1).with("due", 0)))
  action create(k: int): bool = all { not(active(k)), not(unseenReport(k)), state' = created(k) }
  action abort = state' = state

  /// Only the current generation accepts a report. A committed input
  /// increments the work revision without taking away the holder's claim.
  action reportForGeneration(k: int, generation: int): bool = state' =
    if (active(k) and not(domain(k).reported) and generation == domain(k).generation)
      state
        .with("domains", state.domains.set(k, domain(k).with("reported", true)))
        .with("items", state.items.set(k, workItem(k).with("revision", workItem(k).revision + 1).with("due", 0)))
    else state

  action report(k: int): bool = reportForGeneration(k, domain(k).generation)

  /// Bound the newer desired state to one supersession per incarnation.
  /// This makes a new generation due and preserves any outstanding claim.
  action supersede(k: int): bool = all {
    domain(k).generation == 1,
    state' = state
      .with("domains", state.domains.set(k, Absent.with("phase", "created").with("generation", 2)))
      .with("items", state.items.set(k, workItem(k).with("revision", workItem(k).revision + 1).with("due", 0))),
  }

  /// A scan sees durable rows even if every post-commit hint was lost.
  def claimable(k: int): bool = workItem(k).due == 0 and (workItem(k).token == 0 or workItem(k).lease == 0)

  /// Abstract fresh tokens into a finite set. A (key, token) can be renamed
  /// and reused only when no row or live attempt can compare it with the old one.
  def withClaim(s: State, k: int, w: int): State = {
    val row = s.items.get(k)
    val live = Workers.filter(v => s.attempts.get(v).key == k).map(v => s.attempts.get(v).token)
    val limit = Workers.size() + 1
    val available = 1.to(limit).exclude(live.union(Set(row.token)))
    val token = available.fold(limit, (x, y) => if (x < y) x else y)
    val snapshot = {
      key: k, generation: s.domains.get(k).generation,
      revision: row.revision, token: token, canFinish: gateOpen(s.domains.get(k)), sawReport: s.domains.get(k).reported,
    }
    s.with("items", s.items.set(k, row.with("token", token).with("lease", 1)))
      .with("attempts", s.attempts.set(w, snapshot))
  }
  action claim(k: int, w: int): bool = all {
    claimable(k), attempt(w) == Idle, state' = withClaim(state, k, w),
  }
  action crash(w: int): bool = all {
    attempt(w) != Idle, state' = state.with("attempts", state.attempts.set(w, Idle)),
  }

  /// Expiry makes a row reclaimable. A replacement fences the previous attempt
  /// when it commits its fresh token, including for a re-created row.
  def owns(a: Attempt): bool = workItem(a.key).token == a.token
  def current(a: Attempt): bool = owns(a) and domain(a.key).generation == a.generation

  /// The worker acts on the snapshot it took at claim time. Saving the decision
  /// and scheduling the next wake (or deleting the finished row) commit together.
  action commitTurn(w: int, wait: int): bool = all {
    attempt(w) != Idle,
    current(attempt(w)),
    {
      val a = attempt(w)
      val d = domain(a.key)
      val nextDomain = if (a.canFinish) d.with("phase", "finished")
                       else d.with("phase", "waiting").with("remaining", wait)
      val row = workItem(a.key)
      val unseenWake = PreserveWake and row.revision > a.revision
      val released = row.with("token", 0).with("lease", 0)
      val nextItem = if (unseenWake) released.with("due", 0)
                     else if (a.canFinish) NoItem else released.with("due", wait)
      state' = state
        .with("domains", state.domains.set(a.key, nextDomain.with("processedReport", a.sawReport)))
        .with("items", state.items.set(a.key, nextItem))
        .with("attempts", state.attempts.set(w, Idle))
        .with("staleCommit", state.staleCommit or a.token != row.token or a.generation != d.generation)
    },
  }

  /// A failed compare-and-swap rolls back every domain write. Release only
  /// this attempt's claim, preserving the due time set by a concurrent report.
  action discard(w: int): bool = all {
    attempt(w) != Idle, not(current(attempt(w))),
    {
      val a = attempt(w)
      val row = workItem(a.key)
      val released = if (owns(a)) row.with("token", 0).with("lease", 0) else row
      state' = state.with("items", state.items.set(a.key, released))
        .with("attempts", state.attempts.set(w, Idle))
    },
  }
  action returnTurn(w: int, wait: int): bool = any { commitTurn(w, wait), discard(w) }

  /// Remaining ticks represent distance to persisted absolute database times.
  /// Expired and indefinite deadlines are stable under further clock advances.
  pure def elapse(n: int): int = if (n > 0) n - 1 else n
  action tick = state' = state
    .with("domains", Keys.mapBy(k => domain(k).with("remaining", elapse(domain(k).remaining))))
    .with("items", Keys.mapBy(k => {
      val row = workItem(k)
      row.with("due", elapse(row.due)).with("lease", elapse(row.lease))
    }))

  action claimKey(k: int): bool = {
    nondet w = Workers.oneOf()
    claim(k, w)
  }
  action commitKey(k: int): bool = {
    nondet w = Workers.oneOf()
    nondet wait = Set(NoDeadline, Delay).oneOf()
    all { attempt(w).key == k, commitTurn(w, wait) }
  }
  action step = {
    nondet k = Keys.oneOf()
    nondet w = Workers.oneOf()
    any {
      create(k), report(k),
      all { AllowSupersede, supersede(k) },
      claimKey(k), commitKey(k), discard(w), crash(w),
      tick, abort,
    }
  }

  /// Derive obligations from committed domain inputs independently of queue rows.
  val obligationsRecoverable = Keys.forall(k => and {
    (active(k) or unseenReport(k)) == (workItem(k).revision > 0),
    domain(k).processedReport implies domain(k).reported,
    needsTurn(k) implies (workItem(k).due == 0),
    (domain(k).phase == "waiting" and not(domain(k).reported)) implies (workItem(k).due == domain(k).remaining),
    (domain(k).phase == "finished") implies gateOpen(domain(k)),
  })
  val safety = obligationsRecoverable and not(state.staleCommit)

  /// Fair selection is per key. A repeatedly available matching turn gets
  /// enough execution time to commit. A paused or crashed worker may lose its
  /// claim any number of times as long as service eventually meets that condition.
  temporal fairService = and {
    tick.weakFair(state),
    Keys.forall(k => claimKey(k).strongFair(state)),
    Keys.forall(k => commitKey(k).strongFair(state)),
    Workers.forall(w => discard(w).weakFair(state)),
  }
  temporal progress = fairService implies Keys.forall(k => and {
    unseenReport(k) leadsTo not(unseenReport(k)),
    needsTurn(k) leadsTo not(needsTurn(k)),
    (active(k) and (domain(k).reported or domain(k).remaining != NoDeadline))
      leadsTo (domain(k).phase == "finished"),
  })
}
