# Provenance suite APIs

This POC exercises the three-sided provenance contract from
[`docs/design/architecture/provenance.md`](../../docs/design/architecture/provenance.md)
without committing to Sigstore, TUF, or continuity/v3.

It asks:

> Can a producer, resource manager, and target share one profile contract —
> create evidence, store and assemble it, verify it against authenticated
> authority configuration — so that a later well-known profile can replace the
> naive implementation without changing common selection or
> `AuthenticatedEvidence`?

The tests demonstrate the ordinary path with a deliberately naive
`direct-key/v1` profile. A reusable test profile exercises streamed state,
bounded exceptions, assembly pagination, and opaque cursor recovery with real
signatures and Merkle proofs. It does not implement continuity/v3.

## The three APIs

A provenance profile is a configured implementation of a common contract:

```text
ProducerAPI
  CreateEvidence(exact purpose-typed assertion) -> TypedEvidence

ResourceManagerAPI
  ParseHints(TypedEvidence) -> tentative source policy fields
  RequiresEvidenceLog() -> intrinsic common-log requirement
  BeginSupportAssembly(evidence cohort, authenticated config, committed log views)
      -> prepared session: Assemble(agent/targets/evidence references, limits)
      -> shared support + per-agent support/required state updates/continuation
  ObserveDelivery(exact sent plan, normal delivery outcome)
      -> update the profile's RM-local cursor cache
  DecodeAssertion(TypedEvidence) -> untrusted inner statement
  CheckDelivery(TypedEvidence) -> tentative principal and inner TypedAssertion

TargetAPI
  ParseHints(TypedEvidence) -> TentativeHints (identity fields + unverified TypedAssertion)
  RequiresEvidenceLog() -> whether this suite needs OCM Fleet log positions
  BeginVerification(SignedStatement, authenticated profile and authority config)
      -> single-use session: Prepare identifies timestamp bindings;
         Finish authenticates and returns constraints
  Owns(predicate) -> whether this profile applies that suite-owned event
  Apply(authenticated result, verified subject temporal facts)
      -> update suite-owned retained state

ProfileStateTarget (optional TargetAPI facet)
  Checkpoint(authenticated state scope) -> bounded native checkpoint envelope
  AdvanceState(required update, explicit lifecycle statement,
               common lifecycle check, independently verified occurrence)
      -> atomically retain successor + any bounded exception;
         return event acceptance separately from retained progress
```

A `SignedStatement` is one independently authenticated assertion:
immutable `TypedEvidence` plus replaceable `SupportMaterial` used to verify
that evidence. An `AgentPackage` couriers each statement once as an `Item`,
which may also carry that statement's evidence-log inclusion. Root and
supporting items are the same kind of object. The inner statement lives in
the evidence bytes; `Finish` emits it. `SelectAndVerify` takes the package
`Item` so it can verify the sibling inclusion; `VerifyRequest` and `Apply`
take the `SignedStatement`, not the enclosing `Item`. Target deliveries refer
to catalog identities; each selects its own root and permissible supporting
entries. Both standalone evaluation and delivery consume this batch format.

Common resource-manager code never parses `TypedEvidence` bytes. It owns the
immutable evidence repository and assigns each log-required identity one
canonical evidence-log position. Content deliveries look up the installed
profile by provenance type, unwrap the inner statement with
`DecodeAssertion`, then read routing identity with `DecodeDeliveryScope`.
Suite submit APIs such as enrollment do not: they authorize, check, register
the evidence identity, and enqueue one dispatch per currently relevant
agent. That pairing is why statement encodings can stay common while
evidence encodings stay profile-owned.

Native implementations unwrap their own evidence and return identity hints
plus the unverified inner `TypedAssertion`; they do not decode common predicate
bodies. Policy routing reads `hints.Assertion.PredicateType`, with no separate
purpose field. Common code decodes predicate lookup fields only when needed.
The earlier tentative assertion is never promoted into authenticated content:
semantic checks use the assertion returned by successful `Finish`.

Common target code runs the documented selection algorithm:
untrusted provenance type and hints locate `AuthorityConfig`, the first
matching delivery policy supplies an ordered `any-of` profile list,
each candidate runs `Prepare`, occurrence verification, and `Finish`, then
rechecks authenticated content, external principal, configuration, and policy
selection before final temporal comparison. The first complete success wins.
Implementations arrive through trusted software; unknown types fail closed.

Each authority defines profile configurations once. Delivery policies refer to
those configurations by exact digest, and can match one external tenant
partition or default to all partitions. Policies are evaluated in configured
order, and the first match wins. Put tenant exceptions before the match-all
default; an earlier default shadows later exceptions. Policy order is bound
by the authority-configuration digest. Verification failure never falls back
to another policy. References are resolved before any attempt, and authenticated
identity must select the same policy entry as the hints. Configuration
validation checks even shadowed policies' structure and profile references.
Evidence cannot supply anchors or choose historical configuration by digest.

A tenant identity is `(scheme, authority, partition?)`, derived from the
profile-authenticated principal. Producers, signed delivery scopes, and agent
provisioning use that external identity. Internal tenant IDs exist only in RM
configuration and its permission hook. The agent needs no external-to-internal
mapping. Each assertion authenticates under its own source policy. Common
semantics then bind resource intent to its provisioned tenant and fulfillment
relations to the platform-wide provider reference. Each platform has one
provider tenant and zero or more consumers, sharing one API; the provider
reference is provisioned separately from authority/profile definitions.

Lifecycle operations stay typed per mechanism at the resource manager.
Direct-key enrollment is not a generic `RegisterKey` and is not a method of
`DeliveryAgent`. After the RM accepts it, enrollment is ordinary accepted
evidence: the identity is registered once in the evidence log and one
outbox dispatch is created per currently registered agent. Authenticated
predicate type then selects apply: intent predicates use fulfillment apply,
predicates the selected profile `Owns` use the appropriate lifecycle path, and
`trust-config-update/v1` is reserved on the agent. Unknown predicates fail
closed even if policy matched.

## Agent batches and required state progression

An agent is a verifier process and network destination; it can serve several
provisioned targets. `RegisterDeliveryAgent` binds an `AgentID` to those target
routes. Signed target scope remains authoritative, and every operation resolves
its tenant and provider context from local provisioning.

`BeginDeliveryAssembly` pins committed source-log prefixes and prepares native
sessions from RM-local stores. `Next(maxTargets)` fills agents by distinct target
count. For 100 targets across 10 agents with a budget of 25, the four batches
contain target counts `[10,10,5]`, `[5,10,10]`, `[10,10,5]`, `[5,10,10]`.
Secondary statement, operation, and byte limits can shorten a batch. Evidence
is read once per immutable cohort, inclusion proofs are cached at its pinned
log versions, and shared native support is stored once with per-agent overrides.
Each transport packet owns its mutable buffers. `Close` releases preparation;
discarding a session loses no authoritative state.

Large profile gaps use bounded state-only pages before ordinary work. Such a
page carries only the explicit introducing statements and their state-phase
prerequisites. It leaves room for catch-up even when the eventual ordinary
catalog fills the 256-statement limit. Native sessions and parsed material
survive pages and stale retries. Distinct agents can progress concurrently;
an unavailable or rejected recipient does not prevent independent ready work.

`DeliverBatch` first bounds and snapshots the complete packet, verifies named
log consistency, and processes every required `ProfileStateUpdate` in order.
The update references an explicit lifecycle `Item`; fresh authority is never
hidden inside ordinary `SupportMaterial`. Common code independently verifies
its source policy and occurrence, then provides a closed `LifecycleCheck`:
either a successful result or a semantic rejection with no authenticated facts.
Only explicitly eligible native semantic failures and authenticated validity
rejections may reach the exception path. Operational, configuration, structural,
and cancellation failures abort progression.

The native `AdvanceState` validates its structural proofs and expected
predecessor, then atomically retains the successor and any needed bounded
exception. A rejected event can advance this state without gaining authority.
Invalid structure, a stale predecessor, or exhausted exception capacity does
not install that successor. A lifecycle root processed in the current phase
uses its recorded event result and is not applied twice. A retry of an already
introduced lifecycle operation may prove membership under retained state for
read-only reacknowledgement; ordinary `Apply` cannot bypass the required stream
to introduce authority.

Only after required progression completes does ordinary verification begin,
including for completed-generation retries. Successful authentication is shared
by evidence identity under the fixed state/trust view; target scope, provider
relationships, semantic dependencies, basis, and generation admission remain
independent. Legacy suite application invalidates that authentication memo.
The PoC serializes native progression, evaluation, and safe application
acceptance on one verifier. Delayed standalone `SuiteEvent.Apply` checks a
state-version fence. Application callbacks must not reenter the verifier.

`DeliveryOutcome` separates required state completion, lifecycle event results,
and each target's safe acceptance. A complete required phase implies the exact
sent end cursors, even if a principal is exceptional or a target rejects its
work. Stale or partial handling reports a coordinated vector of named common
log checkpoints and opaque `ProfileCheckpoint` values. The RM validates common
branches and dispatches native reports to `ObserveDelivery`, correlated with
the exact attempt. Native handlers validate their own branch/scope and preserve
monotonic caches. The exception index remains local; acknowledging a root does
not assert that every principal under it is valid.

`ProfileStateID` identifies a type and authenticated source/lineage namespace
without exposing a native root. `AgentSupport.ProfileStates` carries the scopes
used by ordinary proofs into the agent packet; required updates name their own
scopes implicitly. These bounded selectors allow coordinated recovery even
when a packet needs no new transition. They promise no progression or root
acceptance. This matters when a lost ACK advances native state within an already
registered common-log prefix: refreshing only the log cursor would miss it.
Stale ordinary work is refreshed independently after successful target results
have been acknowledged.

The RM transport exposes only `DeliverBatch`. Assembly cannot poll a verifier
or producer. A producer creates evidence from its own keys, assertion, and
configured or discovered policy; typed lifecycle submission is separate.
Standard policy/IdP discovery is allowed, but is not implemented here. The
verifier uses only its package and local trusted state, configuration, and
clock. Lost acknowledgements recover through normal delivery responses,
without a checkpoint RPC, re-registration, or silent reset to an empty state.

## Canonical registration and source-log scope

Each concrete common log is identified by protocol kind, source tenant
`(scheme, authority, partition?)`, and authenticated instance lineage. Provider
relations use the provider log; consumer requests use their consumer log.
An agent packet may carry several named updates, with independent retained
checkpoints and correctly scoped per-item inclusions. Indices are comparable
only within the exact same log instance. `EvidenceLogSize` is an aggregate
metric, while `EvidenceLogPosition` returns the full canonical coordinate.

Typed lifecycle handlers use `CommitLifecycle` as RM-local transaction
infrastructure after authorization. All fallible preparation occurs before
commit. The callback receives `EvidenceRegistration` with the existing-or-new
canonical position and exact leaf hash before constructing its native event,
history, and map update. Registration is not a target-verified occurrence and
does not itself authorize a transition. First registration is inert; subsequent
lifecycle admission reuses that position. Native state, common registration,
and outbox records commit together under the PoC's serialized memory mutation.
There is no universal first-registration authority callback.

`ProfileConfig.StateLineage` survives ordinary configuration-digest changes.
Common checkpoint envelopes bind type, source tenant, lineage, format, and
bounded immutable native bytes. Native decoders enforce mechanism-specific
invariants, including continuity's concrete ordering-log binding. Changing a
config digest, losing a cache, or restarting a sender cannot reset target state.
Explicit migration or reprovisioning requires its own authenticated protocol.

## Value ownership

Evidence, package items, published trust configuration, temporal constraints,
and verification results are immutable within common code, including their
nested slices and pointers. Common lookups, selection, normalization, cache
reads, and semantic callbacks share those values directly. The Go types
explicitly document this contract.

External package ingestion and trust bootstrap take independent snapshots.
Copies at profile and time-adapter boundaries isolate their buffers from
common state. Cached results are shared internally, and suite-owned Apply
receives a detached request. Replace an immutable value with a new one when
its content or configuration changes.

## Typing layers

These identifiers are not interchangeable:

- **Provenance type** (`direct-key/v1`) selects the installed verifier.
- **Encoded** is media type plus bytes. `TypedEvidence` embeds it with a
  provenance type. `SupportMaterial` and `TypedManifest` are that same form
  as distinct types: support is refreshable and implied by the evidence it
  accompanies; a manifest is a payload item inside an authenticated
  deployment. `TypedAssertion` is not Encoded — predicate type is purpose,
  not a media type.
- **Media type** is an opaque content interpretation label, identifying meaning
  and encoding for reader or payload-handler dispatch (for example,
  `application/vnd.example.replicas+json`). It serves the same role as the
  server's `ManifestType`.
- **Predicate type** is the inner assertion purpose. Policy matches the
  authenticated value after `Finish`. `ParseHints` and `DecodeAssertion`
  may expose it earlier as an untrusted hint used only to locate policy or
  route a request. Root user predicates in this POC are `deployment/v1` and
  `managed-resource/v1`. `fulfillment-relation/v1` is supporting evidence
  for managed resources only. `direct-key/enrollment/v1` is a suite-owned
  predicate that `direct-key/v1` declares via `Owns` and applies through
  `TargetAPI.Apply`. `trust-config-update/v1` remains an agent-owned
  sibling root predicate.

A deployment assertion carries typed manifests. A managed-resource assertion
carries a resource spec and resource type (API identity, not a media type).
Both root authorizations sign a `DeliveryScope`: the AIP-122 full resource
name of the Deployment or ManagedResource (1-1 with its fulfillment; not an
RM-assigned fulfillment ID), a `TargetID` stand-in for static placement,
generation, and action. The agent applies a managed resource only after
verifying a couriered fulfillment relation that names the derived payload
media type. For `RegisteredSelfTarget`, the API resource type and manifest media
type denote equivalent interpretations of the same spec; apply needs only the
media type. Unused supporting evidence is not authority: a relation couriered
with a deployment does not change apply.

## Fulfillment-relation lookup

Managed-resource and relation `ResourceType` values use the full versionless
`{service}/{type}` identity, for example `kind.open-cluster-management.io/Cluster`.
`protocol.ParseResourceType` constructs an immutable, comparable value with
two nonempty components separated by one slash, without whitespace or extra
path components. Comparison is exact; there is no service normalization, DNS
naming policy, or requirement that the type's service equal the resource name's
service. The wire field remains a JSON string. Common predicate decoders reject
omitted, null, empty, or malformed resource types; assertion encoding rejects
an unconstructed Go zero value before signing. Producers construct the type,
and common consumers trust its syntax invariant. Parsing establishes syntax,
not authenticity: the target decodes the authenticated assertion even when
lookup has already parsed its tentative key.

The authenticated root's full type names the required relation. The structural
catalog retains a private map from discovered types to their first usable
supporting evidence identities and one forward cursor. A cached key returns
immediately. An uncached request resumes scanning and caches usable other keys
along the way, stopping as soon as its key is found. Only end-of-input establishes
absence; later missing-key requests do no further scanning. No per-item hint
results, parsed predicates, or ordinary parse failures are retained.

Unknown couriered provenance types, ordinary native/common lookup parse errors,
missing purposes, and invalid relation keys are skipped. A missing trusted
lookup, or a successful lookup returning nil or the wrong implementation type,
rejects when encountered. An additional claim never overwrites the first mapping
or causes duplicate-claim rejection. The courier can omit other claims, so a
package scan cannot establish global uniqueness.

Only the selected identity undergoes full source-policy, provenance, and
occurrence/temporal verification. Its authenticated purpose, full type, provider
tenant, and media type must pass common semantic checks before a dependency is
recorded. Every selected failure rejects the delivery without trying a later
claim. Unrelated relations are never authenticated; trailing support is not
lookup-parsed. Neither tentative lookup nor unused evidence creates authority,
selected edges, or temporal basis.

The existing 256-statement package cap permits at most 255 supporting items;
each is examined at most once during lookup across requests. Package/per-item
byte and proof limits remain, including structural validation of unused proof
encodings. There is no separate item scan limit. `Verify` and `DeliverBatch`
propagate context through verification and application callbacks; full deadline
cooperation inside bounded lookup and native implementations remains real-agent work.

## Common handlers and ordinary retries

Authenticated predicate dispatch invokes separate deployment and managed-resource
handlers. Each decodes the root once and checks required scope fields, supported
put/remove action, provisioned tenant/target, and authenticated principal tenant
before supporting lookup or manifest derivation. Generation zero is valid for
previously unseen work. Deployment preserves its exact authenticated manifest
sequence, media types, and bytes; managed-resource fulfillment derives a manifest
from the authenticated relation's media type and the root's exact spec bytes.

`NewVerifier(config, lookup)` constructs the common verifier with an explicit
installed `TargetLookup` and its provisioned `Config.Targets`. Every operation
names its target; observations name the target or concrete log scope.
After authenticated bootstrap, `Verify(ctx, AgentPackage, precheck)` returns a
`BatchVerification` with required state progression and independent operation
results. Each successful `VerifiedDelivery` contains an ordinary
`AuthorizedAction`, recognition of previously completed work, or a verified
profile-owned `SuiteEvent`. Common evaluation has no RM or ordinary application
dependency. It executes required log/profile progression but performs no ordinary
effects, ordinary suite `Apply`, or ACK. `DeliverBatch` coordinates that same
evaluation with safe acceptance and returns the normal `DeliveryOutcome`.

The optional generation precheck runs after authenticated scope validation.
It may reject stale work, recognize completed work, or retain an attempt-local
version token or transient guard. It cannot admit a generation or authorize
effects. A cheap precheck is recommended. Without one, an invalid retry that
omits required support can fail before discovering previous successful completion;
the earlier result remains intact. An early completed-generation result skips
supporting lookup, verification, manifest derivation, basis/action construction,
and ordinary acceptance. Required profile/log progression and root verification
still run.
New or in-progress work needs its complete semantics and required support.

For new work, the common handler produces one `deliveryagent.AuthorizedAction`
containing the immutable root evidence identity, authenticated principal and
predicate, exact validated scope, derived manifests, and selected evidence basis.
`NewAgent(verifier, application)` coordinates evaluation with an injected
`Application`. Its `NewAttempt` creates delivery-local operational state without
admitting work. An attempt may implement `GenerationPrechecker`; omitting that
capability defers all progress queries to `Accept(ctx, action)`. Every attempt is
closed on success or failure to release transient state or guards.

`Accept` receives only the completed action and enforces generation ordering
with effects or safe retention of evaluated work. It does not decode assertions
or provenance bytes. An earlier precheck is not a substitute for this final
fence. A successful acceptance permits ACK: effects may have finished, or enough
evaluated work and execution state is retained to resume. Queued applications
must fence later execution against newer accepted generations, including those
not yet applied. Accepted/in-progress work is not completed work. No ACK precedes
evaluation; early completion recognition reuses the prior evaluated result.

`New` composes direct-key verification with the synchronous `MemoryApplication`.
Its mutex covers final generation checks and fake effects; evaluation holds no
application lock. The in-memory application retains detached put actions through
`AppliedDelivery` and clones manifests and basis at acceptance and observation.
Completed retries preserve the original action. Removal deletes the live view
but retains its generation high-water mark, preventing a stale put from restoring
it. The POC has no crash-durable journal. A reusable queued test application
exercises safe acceptance before effects, resumption from retained actions,
and fencing against accepted work. Production agents need not persist every
action or its audit basis.

Fulfillment relations and `trust-config-update/v1` are reserved root predicates
and fail closed even if a profile claims ownership. Other predicates yield a
`SuiteEvent` only when the selected profile's `Owns` permits them. Its `Apply(ctx)`
uses detached authenticated root and finalized temporal facts, checks its state
version, and must succeed before ACK. Required streamed events use the separate
state phase described above.

External-package tests compose the public verifier and independent applications
using real signatures. Mixed-native tests exercise different installed types for
root and relation through the complete delivery/action/acceptance flow. No registry
framework is required.

## Selected evidence basis

The per-delivery session accumulates the evidence used by ordinary semantic
evaluation. After common scope checks and any optional precheck require work, the root
contributes its identity and successful normalized validity basis. Each dependency
contributes after authenticated relationship checks and successful edge recording.
Its contribution is merged once even when shared or previously authenticated;
semantic checks still run on every use. Verification success alone, tentative
lookup, unused cached authentication, and failed profile attempts contribute
nothing.

Contribution tracking is separate from membership in the basis union. If a
temporal basis entry already names a relation, selecting that relation must still
merge its own validity basis. Recovered key-event or other temporal boundary
identities can be absent from the package; basis accounting does not request new
lookup, authentication, or occurrence verification for them. Normalized entries
from dominated constraints remain included.

After successful semantics, action construction materializes a detached,
deduplicated, identity-sorted basis slice from the private session. The POC
retains sorting for deterministic observation; basis order has no authorization
role. The snapshot reads the
accumulated set without walking the recorded dependency edges. Selected edges
still preserve the relationships used.

Required premises complete semantic evaluation while their consumers remain
active. `withNode` rejects active identity re-entry, including on authentication-
cache hits. The final graph-validation helper and both apply gates are removed.
A required failure rejects the delivery before effects, and its session's partial
basis is discarded. Suite-owned events, early rejections, and retries recognized
as completed by the precheck initialize no common basis accounting. Tests cover both private
handler/session seams and the completed actions retained through ordinary apply.
The consumer/provider policy integration checks action basis independently of
inclusion presence across all four logging combinations and ordered policies.

## The naive profile

`direct-key/v1` is a stand-in, not one of the initial production profiles.

- The producer holds one Ed25519 key pair bound to a claimed `oidc-sub/v1`
  principal.
- Enrollment evidence directly shares the public key plus a proof of
  possession. `Finish` authenticates that proof without a retained key.
  `Apply` is the mapping transition: first bind is trust-on-first-use;
  later substitution of an established mapping is rejected. This profile
  does not verify an issuer assertion that the claimant is that subject.
- Delivery evidence carries the inner statement, the signature, and a user
  reference, not the public key. Support material is empty. Verification
  uses only the retained mapping. `Finish` emits the authenticated
  statement; `DecodeAssertion` unwraps it without authenticating.
- `RequiresEvidenceLog` is false and `Prepare` returns no timestamp
  bindings. Delivery policy decides whether inclusion is required; common
  selection also verifies any supplied optional inclusion. `Finish` returns
  no constraints, and normalization yields an unbounded window.

That is weaker than continuity/v3 or Sigstore on purpose. A compromised
resource manager can win the first enrollment bind. It cannot later
substitute an established mapping, forge a delivery signature, or alter
signed content and have the target accept it.

## Temporal comparison status

For wall-clock validity, common temporal checking compares time coordinates.
`ObservedBy` on a
boundary records which authority supplied that boundary; it does not require a
subject observation from the same authority. The helper assumes its subject
times have already been admitted by the trusted-time source policy and
endorsed for that subject by `Finish`. Its current demonstrated rule is that
any one such observation may satisfy the window, and the same observation must
satisfy both establishment and retirement.

The direct-key profile emits no timestamps, and this POC has no concrete TSA
verifier or source policy. Future source and threshold policy should be
authenticated with the authority/profile configuration, use an explicit set
of approved authorities, and reject unconfigured sources. The helper tests
demonstrate coordinate semantics; they do not implement TSA trust policy.

## The three OCM Fleet roles

```text
controlled producer
  - identifies the allowed provenance type and principal authority
  - creates purpose-typed deployment and managed-resource authorizations
  - uses direct-key CreateEvidence and CreateEnrollment
               |
               | TypedEvidence
               v
resource manager
  - performs ordinary API authorization through an Authorizer hook
  - stores immutable TypedEvidence in a common repository
  - resolves each accepted item's source policy and unions its log requirement
    with the installed mechanism's requirement
  - assigns one position per log-required TypedEvidence identity (root,
    supporting, and lifecycle), independently of delivery or target fanout
  - enqueues separate delivery/outbox records; a log index is not a retry
    handle
  - prepares agent-first target batches with one statement catalog per agent;
    registered items carry inclusion under their named source-log update
  - assembles proof material only from local stores and acknowledgement caches
  - submits typed direct-key enrollment the same way: register, enqueue,
    then Dispatch to every currently registered agent
  - assembles empty support material for this profile
  - has an explicit CompromisedManager attack harness
               |
               | untrusted package
               |   AgentPackage
               |     EvidenceLogs   []named checkpoint + consistency
               |     Statements     []Item, each exact identity once
               |     ProfileUpdates []ordered required native transition
               |     Deliveries     []target/root/support references
               v
delivery agent
  - is bootstrapped with authenticated AuthorityConfig
  - never returns to TOFU after initialization
  - first bounds and snapshots the whole couriered package; it rejects
    duplicate evidence identities, bounds checkpoint-root encodings, and
    validates every supplied proof's encoding
  - verifies named consistency through `temporal.PrepareLogs`, then runs
    required lifecycle progression before ordinary target work
  - verifies each reached item's occurrence against its own source instance;
    log consistency remains retained even when later work rejects
  - uses one private `verificationSession` per delivery to select and verify
    the root and any semantically selected supporting items through
    `SelectAndVerify`; successful results are memoized by evidence identity
    under the fixed trust/state view across target sessions; semantic callbacks
    check tenant and target relationships on every use, including cache hits
  - incrementally locates the first usable relation claim for the root's full
    resource type, using native assertions and common predicate parsing; the
    lookup stops at its requested key and grants no authority or dependency edge
  - verifies only that selected relation, with no alternative-relation fallback
  - leaves unused supporting inclusions cryptographically unverified
  - derives one AuthorizedAction for ordinary work after all required semantics,
    with exact root identity, principal, scope, manifests, and selected/temporal basis
  - passes only that action to application-owned acceptance under a final
    generation fence; optional precheck precedes support; ACK follows evaluation
    and safe acceptance, which may precede effects in a queued application
  - the default memory application detaches put manifests/basis and retains
    only the generation marker after removal
  - projects the **root** `VerificationResult` into `ApplyRequest.Temporal`
    (used-supporting positions stay on that node's result, not in Apply)
  - dispatches on authenticated predicate type: intent apply, profile-owned
    state phase or suite Apply, or the reserved trust-config-update handler
               |
               | DeliveryOutcome: state completion + event/target results
               | and relevant log/profile cursor vector on stale/partial work
               v
resource-manager caches: common log branches + opaque native feedback
```

Storage is in memory. Each source-tenant evidence log is an RFC 6962 Merkle tree. The honest
RM assigns each log-required `TypedEvidence` identity one canonical leaf at
registration, not per delivery or outbox entry. Retrying or reusing evidence
does not append it again. A package with registered items carries named
checkpoint transitions and consistency proofs, and each registered `Item`
discloses its position. A policy can require root logging, support logging,
both, or neither. Mechanism requirements cannot be disabled by policy. The
verifier recomputes the evidence identity from the adjacent statement; inclusion
does not serialize a leaf digest. Unrelated accepted-evidence leaves are skipped via consistency, not listed. The agent
accepts a supplied log update only when `From` equals its retained checkpoint;
an older `From` is stale even if Merkle consistency against the retained head
would succeed. Consistency and item occurrence are separate checks; an
unlogged root can accompany logged support. The verification session calls
`SelectAndVerify` for the root and any used supporting Item. Repeated
authentication of an identity reuses the successful result; each semantic use
still checks its tenant relationships. Assertion purpose selects provenance
policy regardless of package position; predicate dispatch determines whether the root can produce
an action or apply a suite-owned control event. Unused supporting inclusions
are structurally checked but not cryptographically verified. There is no
full attestation graph, credential presentation, rotation, or historical cutoff
yet. Those belong to the hybrid attestation POC and the mature profiles. This suite implements only
`RegisteredSelfTarget` for fulfillment relations.

## Security cases pinned by tests

| Scenario                                                                                                                | Result                                                                                                                                                    |
| ----------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Producer enrolls and signs a `deployment/v1` authorization                                                              | Target applies the typed manifests                                                                                                                        |
| Enrollment is logged and Delivered to every registered agent                                                            | One evidence-log leaf and two dispatches; both agents Apply the mapping; later content consistency-proves over the enrollment leaf                        |
| Root plus two supporting statements under log-required policies                                                         | Three new evidence-log leaves; stored delivery holds identities, not duplicate bytes                                                                      |
| Same supporting evidence reused in a later delivery                                                                     | First index retained; log grows only for new evidence                                                                                                     |
| Same evidence resubmitted after intervening leaves                                                                      | Canonical index does not move; no new leaf                                                                                                                |
| Duplicate supporting evidence in one acceptance                                                                         | One leaf; stored support lists the identity once                                                                                                          |
| Root repeated in support                                                                                                | Omitted from stored support; one leaf                                                                                                                     |
| Accept without a registered route, then Dispatch                                                                        | Evidence is registered; outbox stays pending until the route exists; Dispatch does not append                                                             |
| Acknowledged Dispatch retry                                                                                             | No-op; no new leaf and no repeated authorization                                                                                                          |
| Common reserved relation or trust-update root, even when a profile claims ownership                                     | Fail closed without suite `Apply` or ordinary effects                                                                                                     |
| Policy-matched predicate the profile does not `Owns`                                                                    | Fail closed without calling suite `Apply`                                                                                                                 |
| Producer signs a `managed-resource/v1` spec with an addon-signed fulfillment relation                                   | Target applies the derived manifest of the relation's media type; supporting items carry inclusions at their canonical indexes                            |
| Managed resource with no relation, wrong resource type, or unenrolled relation signer                                   | Rejected                                                                                                                                                  |
| Fulfillment relation couriered with a deployment                                                                        | Ignored; deployment apply is unchanged                                                                                                                    |
| Tampered unused supporting inclusion                                                                                    | Ignored; deployment still applies                                                                                                                         |
| Malformed proof digest on unused support                                                                                | Rejected during structural catalog validation                                                                                                             |
| Tampered used supporting inclusion                                                                                      | Rejected; checkpoint still advances                                                                                                                       |
| Missing used supporting inclusion under a log-required policy                                                           | Rejected; checkpoint still advances                                                                                                                       |
| Unknown root predicate                                                                                                  | Fail closed                                                                                                                                               |
| Authenticated fulfillment relation presented as the root                                                                | Rejected by predicate dispatch; no effects                                                                                                                |
| Original intent reused as a dependency of a later delivery                                                              | Same assertion-purpose policy; verified once per identity in each delivery                                                                                |
| Cached authentication used for different semantic tenant checks                                                         | Matching use succeeds, mismatched use fails; one profile attempt, no edge from the rejected use                                                           |
| Selected root/relation with retained temporal boundary evidence                                                         | Completed action includes selected identities and successful normalized boundary basis, without new proofs for retained identities                        |
| Independently authenticated but unused evidence, or failed profile attempt                                              | Its distinctive evidence basis is excluded                                                                                                                |
| A temporal basis entry already names a subsequently selected relation                                                   | That relation's own validity-basis contribution is still merged                                                                                           |
| Shared dependencies used repeatedly                                                                                     | One contribution per selected node, one authentication per identity, semantic checks on every use, and a detached sorted snapshot                         |
| Circular or invalid required premise, including cached authentication, or an exhausted active-depth/selected-edge bound | Evaluation rejects without an action or effects despite earlier partial basis accumulation                                                                |
| Complete ordinary action and mutated applied observation                                                                | Root identity, principal, scope, predicate, exact manifests, and basis are retained; observation changes cannot alter retained or cached data             |
| Managed-resource spec with internal whitespace and a misleading tentative media type                                    | Final manifest uses exact authenticated spec bytes and the authenticated relation's media type                                                            |
| Removal action                                                                                                          | Complete action is derived before apply; afterward only the generation marker remains                                                                     |
| Concurrent ordinary deliveries                                                                                          | The application fence retains the newer accepted action                                                                                                   |
| Root and relation use different installed provenance types                                                              | Each uses its own real native verifier/source policy through Deliver and retains the common action                                                        |
| Real suite-owned enrollment or conflicting key replacement                                                              | Apply receives authenticated root and finalized temporal facts; real Apply failure rejects before acknowledgement while retaining the verified checkpoint |
| Deployment item missing manifest media type                                                                             | Rejected                                                                                                                                                  |
| Resource manager signs a delivery with an unenrolled key                                                                | Rejected                                                                                                                                                  |
| Resource manager changes assertion bytes after the user signs                                                           | Rejected by content digest binding                                                                                                                        |
| Resource manager wins first enrollment for a claimed subject                                                            | Accepted (TOFU limitation)                                                                                                                                |
| Resource manager substitutes the key after the mapping is retained                                                      | Rejected                                                                                                                                                  |
| Resource manager bypasses RBAC but forwards genuine evidence                                                            | Accepted by the agent                                                                                                                                     |
| Unknown root provenance type                                                                                            | Fail closed                                                                                                                                               |
| Unsupported provenance type or unreadable predicate encountered during supporting lookup                                | Skipped; required relation must still be found and fully verified                                                                                         |
| Trusted lookup missing, or reporting success with nil/the wrong implementation type                                     | Rejected when encountered                                                                                                                                 |
| Second bootstrap of an initialized verifier                                                                             | Rejected                                                                                                                                                  |
| Lost acknowledgement then retry                                                                                         | Completed resource generation is a no-op; manager cache catches up via stale-checkpoint recovery                                                          |
| Public verifier with independent application                                                                            | Verification produces a complete action without effects; acceptance owns the final fence                                                                  |
| Optional precheck and invalid completed retry                                                                           | Early lookup succeeds without support; deferred lookup may reject the retry without changing earlier completion                                           |
| Generation advances between precheck and acceptance                                                                     | Final acceptance rejects stale work and preserves newer effects                                                                                           |
| Queued acceptance before effects                                                                                        | ACK follows full evaluation and retained work; incomplete in-progress retries still require support                                                       |
| Newer accepted generation has no effects yet                                                                            | Queued execution rejects older work against the accepted high-water mark                                                                                  |
| Evaluation or acceptance fails                                                                                          | No ACK or accepted-generation advancement; transient guards and attempts are closed                                                                       |
| Completed put or removal retried without support                                                                        | Root still verifies; no support lookup or manifest derivation; original live view or removed state is preserved                                           |
| Invalid signature or scope on a completed key                                                                           | Rejected before the generation no-op                                                                                                                      |
| Scope/action mismatch, or stale generation found by the default precheck, with unusable support                         | Rejected before supporting lookup or verification                                                                                                         |
| Higher managed-resource generation without its relation                                                                 | Rejected without advancing the generation marker                                                                                                          |
| Removal loses its acknowledgement, then retries; a stale put follows                                                    | Retry succeeds, checkpoint recovers, and the retained removal generation rejects resurrection                                                             |
| Missing, null, empty, or malformed resource type                                                                        | Rejected at common predicate decoding; unconstructed producer values cannot be encoded for signing                                                        |
| Lost acknowledgement, other target advances the log, then retry                                                         | Agent reports a stale checkpoint; manager rebuilds proofs without appending evidence                                                                      |
| Rejected delivery after a verified log update                                                                           | Log checkpoint advances; its normal failure response updates the manager cache without applying or growing the log                                        |
| Package constructed from an older `From` than the retained checkpoint                                                   | Stale, even when equal-size RFC 6962 consistency against the retained head would no-op, and even when the successor lags or forks that head               |
| `From` newer than retained, or same-size different `From` root                                                          | Rejected as a log fork, not reported as stale                                                                                                             |
| Delivery to B while A is idle, then delivery to A                                                                       | A's consistency proof covers B's leaf without disclosing B's evidence                                                                                     |
| Root Item inclusion does not prove root evidence identity                                                               | Rejected                                                                                                                                                  |
| Forked or skip-ahead log proofs                                                                                         | Rejected as a log fork, not reported as stale                                                                                                             |
| Duplicate root/supporting identity in one couriered package                                                             | Rejected before log preparation or apply                                                                                                                  |
| Requested relation at the last supporting position within the 256-statement package cap                                 | Found without a separate item scan limit; each supporting item is lookup-parsed at most once                                                              |
| Repeated lookup for a discovered key or an exhausted missing key                                                        | No additional lookup parsing                                                                                                                              |
| Additional relation claims for a discovered type                                                                        | Preserve the first mapping; trailing claims remain unparsed unless another lookup reaches them                                                            |
| Good selected relation followed by a bad same-type claim                                                                | Accepted without examining the later claim                                                                                                                |
| Bad selected relation followed by a good same-type claim                                                                | Rejected without examining the later claim                                                                                                                |
| Unrelated type with a well-formed bad inclusion                                                                         | Never occurrence-verified; requested relation still applies                                                                                               |
| False tentative relation purpose or resource type                                                                       | Rejected by authenticated reselection/semantic checks; no dependency edge                                                                                 |
| Shared issuer, distinct consumer/provider partitions with the same subject                                              | Separate principals; relation uses provider policy and provisioned tenant                                                                                 |
| Consumer/provider policies independently require logging                                                                | All four combinations apply; only required identities register and retries add no leaves                                                                  |
| Mechanism requires logging while delivery policy makes it optional                                                      | Inclusion remains required at RM and target                                                                                                               |
| Tenant exception before default, or default before exception                                                            | First match controls logging at RM and target, including consumer/provider policies and retries                                                           |
| First matching policy fails while a later policy could verify                                                           | Rejected without policy fallback                                                                                                                          |
| Omitted tenant hint would select a different policy entry                                                               | Rejected after authentication                                                                                                                             |
| Missing or duplicate profile configuration references                                                                   | Invalid configuration before profile attempts                                                                                                             |
| Caller has the same issuer/subject but another tenant partition                                                         | RM rejects enrollment or delivery                                                                                                                         |
| Authenticated relation with a mismatched or missing platform provider reference                                         | Rejected before dependency selection or apply                                                                                                             |
| Signed delivery scope                                                                                                   | Carries external tenant identity; internal routing ID stays in RM permission requests                                                                     |
| 100 targets across 10 agents, 25-target batches                                                                         | Fill agents as 10/10/5, then 5/10/10; one prepared session across batches                                                                                 |
| One agent with independent target generations                                                                           | Each tenant/target/resource has its own generation fence; cached authentication cannot retarget a signed scope                                            |
| Shared provider relation used by two targets                                                                            | Authenticate once under the frozen state view; evaluate each target's semantics independently                                                             |
| Statement limit or full ordinary catalog with pending state                                                             | Shorten target batching or send a separate bounded state-only page                                                                                        |
| Unavailable route alongside ready work                                                                                  | Ready agent continues; unavailable outbox work stays pending                                                                                              |
| Bad enrollment with valid native structure and unrelated good work                                                      | Retain native successor plus bounded exception; reject the bad event and accept unrelated work                                                            |
| Invalid later state proof                                                                                               | Retain the verified prefix, report both cursor types, and run no ordinary work                                                                            |
| Exception capacity exhausted                                                                                            | Refuse that native successor while retaining independently verified common-log progress                                                                   |
| Completed target retry with new required state                                                                          | Process required state before the ordinary completion shortcut                                                                                            |
| Lost lifecycle ACK through JSON transport                                                                               | Recover both cursors through one normal stale response; no duplicate transition or log leaf                                                               |
| Ordinary proofs prepared before an unacknowledged native advance within the same common-log prefix                      | Report the explicitly named native scope without a required update, then repin only the stale work                                                        |
| Delayed suite application after verifier state changes                                                                  | Reject the stale apply; reevaluation can produce a fresh fenced event                                                                                     |
| Lifecycle first registered before admission, or native preparation fails                                                | Registration is inert and its position is reused; preparation failure commits nothing                                                                     |
| Packet mutation or proof reads concurrent with new appends                                                              | Repository/proof caches remain isolated; pinned Merkle proofs remain valid without races                                                                  |

## Run it

From this directory:

```sh
go test -race ./...
go vet ./...
```

No external identity provider, database, or transparency service is required.
Standalone `poc/` modules are intentionally outside the Nx project graph.

## File guide

| Path                                                                         | Purpose                                                                                                                                                                                                                                           |
| ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `protocol/`                                                                  | TypedEvidence, Item, Principal, AuthorityConfig, selection coordinator (`SelectAndVerify` on Item), evidence-log update and inclusion, ordered-log and validity-window types, `VerifiedSubjectTemporalInfo` on `ApplyRequest`, and the three APIs |
| `internal/merklelog/`                                                        | In-memory RFC 6962 compact-range store copied from the v3 POC                                                                                                                                                                                     |
| `temporal/`                                                                  | Named source-log preparation through `PrepareLogs`; memoizing `VerifyOccurrence`                                                                                                                                                                  |
| `internal/statefixture/`                                                     | Reusable test profile with real signatures and RFC 6962 native proofs for progression, exceptions, and feedback; not continuity/v3                                                                                                                |
| `directkey/`                                                                 | Naive profile: enrollment, signature encoding, retained mapping, trivial Prepare/Finish session                                                                                                                                                   |
| `producer/`                                                                  | Controlled-producer role                                                                                                                                                                                                                          |
| `resourcemanager/`                                                           | Authorization, canonical registration/native unit of work, source logs, outbox, reusable assembly, agent-first batching, cursor feedback, compromise harness                                                                                      |
| `deliveryagent/`                                                             | Bootstrap, bounded agent catalog, ordered state phase, shared authentication with per-target semantics, fenced safe acceptance                                                                                                                    |
| `provenance_test.go`, `policy_integration_test.go`, `state_contract_test.go` | End-to-end guarantees, source-tenant isolation, streamed state/exception/cursor recovery, and accepted direct-key TOFU limitation                                                                                                                 |

## Recommended next experiments

1. Implement continuity/v3, Sigstore, and TUF behind the same three APIs.
2. Stop at `AuthenticatedEvidence` and hand the result to the hybrid
   attestation graph instead of applying a delivery authorization here.
3. Implement `trust-config-update/v1` on the agent-owned handler, still
   through the same evidence log, selection, and delivery path.
4. Recover external tenant partitions from real credentials and exercise a
   second authority in the same package.
