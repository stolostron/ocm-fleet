# Go lint tooling

We build golangci-lint in this isolated Go module to host custom domain and
architecture analyzers alongside the stock linters. The shared configuration
enables Go modernization checks, including the `mapcopy` plugin, and runs
`domainconstruct`, `domainzero`, and `domainserialization` in normal linting,
verification, and editor diagnostics. Domain packages declare the contracts
that apply to their types and functions. See [enrolling domain types](#enrolling-domain-types)
for application changes, [domain flow analysis scope](#domain-flow-analysis-scope)
for the detection contract, and [working with the tool](#working-with-the-tool)
for build and test commands.

## VS Code diagnostics

The workspace settings configure the Go extension to invoke our
`golangci-lint-editor` companion on save. Build the lint tools with
`npx nx run ocm-fleet:setup:golangci-lint`. After changing the alternate tool path,
reload the VS Code window so the extension uses it.

Saving a Go file checks its containing module, including tests and dependent
packages within that module. Golangci-lint reuses cached package findings when
source and dependencies are unchanged; package loading and formatting checks
still have overhead. The first run needs to warm the analysis cache. Nx manages
the tool build, while the linter's package cache handles incremental analysis.

The adapter retains the last complete report for each checked module and returns
the combined findings to the Go extension. This compensates for the extension
clearing its lint diagnostics after every invocation. Findings disappear when
their module is checked successfully after a fix, or their source file is
deleted. A build or tool failure preserves the previous complete findings and
adds a diagnostic on the module's `go.mod`; package-loading errors also appear at
their source locations. Retained positions are bounded by the saved file's
current length if edits removed their original lines.

Use **Go: Lint Workspace** to check all registered Go modules and populate the
complete workspace report. On-save checks update only the containing module;
other modules retain their last checked findings until checked again. This also
means changes to dependencies shared across modules need a workspace check.
Standalone `poc/` experiments are excluded from workspace checks.

Reports live under `.nx/workspace-data/go-lint-editor/`, separately for each
VS Code process. Changes to the lint and formatting tools, their configuration,
flags, or analysis environment invalidate the retained reports. Canceled runs leave the stored
reports unchanged, and OS file locks serialize concurrent report updates. To
discard retained diagnostics, remove that directory and run **Go: Lint Workspace**.

## Domain audits

To run only the server's domain audits, use this target from the repository root:

```sh
npx nx run server:lint:domain
```

Findings produce a nonzero exit status and a JSON report at
`.nx/reports/domainconstruct/server.json`, in addition to normal linter output.
The same run writes `server.md`, with separate main and test Markdown and JSON
reports. Test scope includes test files and recognized test support packages;
mixed-purpose ordinary files count as main code. Links target files, with line
and column numbers alongside them so they work in VS Code.
When type checking fails, the audit reports the failure and retains the last
complete report.
Each domain issue has a `Domain` object containing its rule, certainty, operation,
source expression, full type identity, member path, reason, primary location, and
ordered provenance. The [diagnostic format](#diagnostic-format) keeps these fields
independent of the English message.
The target builds the tool and checks its configuration first. It includes test
files and honors the shared generated-file policy. It selects `domainconstruct`,
`domainzero`, and `domainserialization` with `--enable-only`, independently of
their enablement in the shared config. Configured module plugins belong to
golangci-lint's `standard` group.

`domain:constructors` enrolls a type in construction and zero-value checks.
Serialization checks apply to enrolled values at recognized codec calls,
including inside unannotated envelopes. A `domain:boundary` declaration adds
a custom serialization entry point. A `domain:snapshot` marker independently
checks a snapshot for recursively plain data. The analyzers also validate
directive declarations.

Two checks can report with no directives. `domainzero` protects inferred
non-nil error sentinels against reassignment and address-taking by other
packages. `domainserialization` checks the shared `optional.Optional[T]` at
codec boundaries, including when `T` is a plain type.

### Domain flow analysis scope

Constructors, aggregate methods, and boundary tests establish the application's
domain invariants. The analyzers check uses of identifiable domain values in
models, callers, adapters, and tests. They follow ordinary typed Go operations
where the relevant evidence is visible locally, in a declared contract, or in
a bounded summary of a helper. See [domain ownership](../../server/docs/domain.md#field-access-and-getters)
and [boundary representations](../../server/docs/serialization.md).

| Domain task | Example covered by the tests | Where the proof can stop |
| --- | --- | --- |
| [Construct a value](#construction-checks) | Converting a raw string to an enrolled ID bypasses its constructor. Forwarding an already valid ID preserves it. | Follow identifiable concrete types and declared construction permissions. Arbitrary generic transformations can hide the type. |
| [Return or transfer mutable data](#construction-checks) | Copying a slice of manifests copies each row's byte-slice header. A caller can still change shared bytes. Cloning each row's bytes detaches them. | Follow the references visible at the return or store. Reconstructing map-entry history or correlating independently selected pointers is best effort. |
| [Initialize a collection](#zero-value-flow) | Returning a partly filled slice of IDs can expose an invalid zero. A stable loop that fills every slot from valid IDs establishes the result. | A changing alias across iterations or multiple dynamic slice offsets can defeat a coverage proof. |
| [Handle errors and absence](#zero-value-flow) | A lookup that returns a value, presence flag, and error requires the caller to handle absence even after checking the error. Returning a valid fallback on absence keeps the use clean. | Follow the matching statuses or the declared forwarding contract. Hidden callback effects and arbitrary helper chains are best effort. |
| [Cross a codec boundary](#serialization-contracts) | JSON encoding accepts an envelope containing a domain ID with a valid JSON contract and flags an encoded member that lacks one. | Check identifiable payloads and decode destinations at recognized entry points. Reflective writes and runtime-selected destinations may be opaque. |

The [enrollment suite](../domain-enrollment.test.mjs) exercises real server
types and methods. Its [typed client](testdata/enrollment/flows.go) shows
violations beside valid uses. Its [manifest handoffs](testdata/enrollment/handoffs)
check which storage a caller can mutate after a return or append. The
[analyzer tests](domainconstruct) cover individual language forms, cutoffs,
and expected diagnostics.

#### What defines done

The detection contract consists of finite, named examples and their expected
outcomes. Each example specifies the domain operation, the evidence needed to
decide it, and a safe control. Renaming a local leaves the same proof in place.
Combining two supported forms can require a new inference, such as determining
whether two separately selected pointers denote the same storage.

1. **Select cases before implementation.** Record the cases and their allowed
   variations in the issue or PR. Ground each in application code, an observed
   authoring mistake, or a concrete upcoming feature. Reuse a named test when
   it already exercises the case. Specify the rule, operation, certainty, clean
   control, and where analysis may stop. Fix the inputs of any generated cases
   at the same time.
2. **Check expectations against the domain behavior.** For ownership, mutate
   the returned data or caller buffer in Go and observe which object changes.
   For construction, absence, and codecs, use the type's declared contract.
   Assert the finding at the operation and keep the safe control clean.
   **Known** requires evidence that the violation occurs at that operation.
   **Possible** requires evidence for both a violating path and a valid one.
   An exhausted proof supplies no evidence by itself.
3. **Classify review findings against the contract.** A failing agreed case, a
   demonstrated regression on actual application code, or an ordinary tool
   failure blocks the change. A small synthetic example is enough to disprove
   an agreed case. For an application regression, show the lost detection or
   new false warning on the same input with the base and proposed analyzers.
   A variation that needs a new inference is a separate scope proposal.
4. **Finish when the agreed examples and existing checks pass** and each
   required audit difference is explained. If a case proves too costly, the
   maintainer can keep the working baseline or explicitly narrow the guarantee
   to an idiom that serves the same domain task. Record the forgone detection
   and the revised unsafe and safe examples before changing the expectations.

Run `npx nx run ocm-fleet:test:golangci-lint-module` for the analyzer tests
and `npx nx run go-lint-tool:test-enrollment` for application behavior. Both
are part of `npx nx run go-lint-tool:test`. For a proposed reduction in
precision, also compare `server:lint:domain` on the same enrolled server tree
with each analyzer. Compare the full `Domain` records for production and test
code, preserving duplicates and the order of each finding's provenance. Report
order can vary. Account for each difference, exercise the inference being
removed, and apply the [latency criteria](#analysis-performance).

#### When to spend time on another review

Set a budget for discretionary investigation when selecting the cases. Repairing
and verifying an agreed case uses the existing scope. Reopen the search when
there is an application decision that another review could change. Compare its
cost with using the tool on the application and addressing the defect there.

For a proposed investigation, let `p` be its chance of yielding a useful new
fix and `q` the chance, conditional on that fix, that the application would
otherwise incur avoidable cost `H`. Let `F` be the incremental cost of making
and maintaining the fix early and `C` the cost of the review, including delay
to application work. In common units, the investigation pays for itself when
`p × (q × H − F) > C`. Stop when even an optimistic estimate falls below
break-even. Use application evidence to estimate exposure. Count the cost of
an entire proposed series of reviews up front.

#### Local flow behavior and limits

The following examples describe what the analysis can infer when the relevant
facts are visible. Existing fixtures protect the cases they exercise. At a
cutoff, operations that can be decided independently still receive their usual
checks.

The [inventory resolver](../../server/internal/application/inventory_report_service.go)
ranges over aliases, assigns `target, found = name, true` on a successful
lookup, and checks `found` before returning `target`. The loop may run zero
times. The local guard establishes exactly the fact the return needs.

A copied struct retains the ownership of each reference-bearing field, whether
it came from a map lookup, a slice slot, or a range value. A fresh outer slice
can carry protected and independent references in different slots or fields.
A field replacement updates just that field in the backing slot. A pointer
to a fixed slot keeps the backing it addressed if the slice is later rebound.
If a branch selects between fixed slots, a store through the pointer changes
the selected slot on each path. A return of the whole slice can expose a
protected reference on every path even when the reference occupies different slots.
Repeated writes through an unchanged pointer follow the same selected slot.
A fixed address considers the views whose length can contain the index.
An inner slice retains its backing when copied into an outer slot. Stores
through a caller's slice are checked against the backing reached at the store,
including after naming a field, ranging over a caller's map or the visible
values of a local map literal, or slicing an
array reached through a caller's pointer. A branch that selects fresh backing
makes the exposure possible, including when the slice is held in a by-value
wrapper. A shallow conversion preserves the source's field bindings. The
snapshot contract treats a copied `time.Time` as a value. An explicit
`*time.Time` still carries writable storage.

A range or spread reads elements up to the view's length. A copy also respects
the destination's length, and a slice-to-array conversion reads the converted
prefix. A descriptor handed off to a caller exposes slots up to capacity.
Copying into fresh outer storage with `copy`, `slices.Clone`, or an assignment
in a loop retains the references carried by the source elements. An append
retains references in both its existing prefix and its added elements.
For identifiable local backing, check the references that survive at the
handoff, including references initialized in a freshly allocated row.
A spread into an empty, zero-capacity destination puts every added reference
in fresh backing. A range over the full result can detach each reference.
For caller-reachable or protected backing, check the write at the append.
If reuse and allocation are both possible, the write reports **possible**.
Clearing the result covers the added slots. Clearing a shorter alias can
leave those slots reachable through its capacity.
When either operand of `copy` can be empty, a transfer
into caller storage is possible. A definite copy or clear replaces the
covered bindings. The original length can cover every populated slot even
when the numeric length is unknown. A clear with a variable start preserves
evidence for slots it may skip. A write through a possibly extended view can
also populate spare capacity. A fixed upper bound limits a transfer even
when the lower bound varies. A reslice also inherits a known parent capacity
as an upper bound.

A named view retains its known length and capacity. A type assertion or type
switch on a caller interface retains the backing of the recovered slice. Calls
that copy or clear slots apply their effects as the expression is evaluated, including
in comparisons and before the next call on the right side of a parallel
assignment. The proof can stop when a transfer depends on both a dynamic
source offset and the destination's spare capacity, or when one expression
mutates the same backing several times. Exact overlap for dynamic offsets,
compound `select` and `switch` operand effects, and `unsafe` operations are
also outside this proof.

A sequential loop can establish a whole row with either a row assignment or
individual writes to its required fields. Straight-line per-index replacements
in a range or counted loop update each slot in a stable view with proven
coverage. A read at the same index supplies that row's binding, which a
scalar-only edit to the range value preserves. A whole-slice copy from the
changing view stops this proof. Copies in a loop account for slice lengths
that visible rebindings can change between iterations. A loop
that may skip replacements retains possible references. For a bounded
collection with partial field writes, the diagnostic follows the field whose
initialization remains unproven. A later field reset can invalidate the
nonzero value established by a complete fill.

A deferred closure body still receives checks for visible protected writes.
A captured descriptor rebound after registration can reach different storage
at exit. Inferring which binding the closure uses is best effort.

Encoding checks use concrete values discovered during the bounded origin walk,
including directly boxed scalars. Opaque origins and distinct aggregate origins
have a finite search budget. When the walk exhausts that budget, an unseen
payload can go unchecked. A missing-codec diagnostic requires a concrete type
and an identified codec requirement.

At a cutoff, check the visible operation and drop any inference that depends
on the hidden effect. For example, returning an aggregate's private map
exposes it regardless of what a caller later does. Passing a zero local to an
unknown output function leaves evidence for a **possible** zero at a later
use. Passing an already-valid value to that function supplies no new zero
evidence by itself. For a decoder, a visible alternative
destination can invalidate a prior value even when success cannot prove
which slot was initialized. Independent copies, typed writes, and direct
uses still receive their ordinary checks. Exhausting a work budget also
leaves an incomplete proof. Reserve **known** for violations the available
evidence establishes.

Publication records which storage was shared. Assigning `published = a[:0]`
exposes backing elements up to the slice's capacity. A later operation can
weaken a fact about `a[i]` when a visible argument, receiver, capture, or
bounded helper summary reaches the overlapping storage. An opaque `f()` or
a completion signal alone leaves the prior fact intact.

A local channel check can use a visible send to associate a received value
with its backing storage, including in a `select`. Queue history and hidden
producers are best effort. Check each visible send, receive, and handoff at
the operation itself.

Go's `unsafe` memory operations are out of scope for the domain audits.
`domainzero` treats unsafe builtins and conversions through `unsafe.Pointer`
as opaque. The analyzer can miss reads and writes through pointer arithmetic
or pointer round trips through `uintptr`. Ordinary typed operations still
receive zero-value checks.

### Enrolling domain types

Keep the linters enabled in normal verification. Declare applicable contracts
for new types and work through related existing types one at a time.

1. Identify the type's invariants, absence cases, and construction paths.
   Trace the callers and the boundaries where it is stored or sent. See
   [Domain](../../server/docs/domain.md) and
   [Domain serialization](../../server/docs/serialization.md).
2. Declare the construction, snapshot, presence, or codec contracts that
   apply. Run the [focused audit](#domain-audits) to find affected uses.
3. Fix producers, consumers, adapters, and
   [domain fixtures](../../server/docs/testing.md#domain-fixtures) in the
   enrollment change. For a confirmed analyzer error, apply the
   [flow analysis scope](#domain-flow-analysis-scope) and add a regression
   case for the affected guarantee. Document narrow exceptions at the site
   that needs them.
4. Run `npx nx run server:verify` before moving on to the next type.

### Construction checks

Opt a type into construction checks in its declaration's doc comment:

```go
// ResourceID identifies one resource within its collection.
//domain:constructors NewResourceID
type ResourceID string
```

The space-separated names identify functions in the type's package that may
construct its representation. Methods declared in that package use
`Receiver.Method`, for example `Alias.Ref`. Include a root hydration function
or private compatibility helper only when it deliberately restores this type
under the root's hydration contract. A function's name alone grants no permission, and permission applies
only to the listed type and function body, excluding nested closures. Tests
receive the same checks as production code. For fixture construction and
exceptions, see [Domain fixtures](../../server/docs/testing.md#domain-fixtures).

Defined scalars, arrays, and structs are supported. Arrays cover opaque values
such as UUIDs; element writes and mutable slices require representation ownership.
Aliases resolve to their original
type when checking callers, but cannot declare a separate policy. Put directives
on individual types in grouped declarations. Missing functions, unsupported
declarations, and misspelled directives are diagnostics, rather than silent
exemptions. Imported callers receive policies through Go analysis facts.
Generic containers propagate the policies of their concrete members. Only
non-generic type declarations can carry their own domain policy.
The shared `server/pkg/optional.Optional[T]` has the explicit container contract
described under [shared optional storage](#shared-optional-storage).

The audit rejects unchecked conversions into a protected type, implicit constant
construction in assignments/arguments/returns/containers, operators that produce
new protected values, populated struct literals, field writes, and conversions
that expose a mutable pointer to the representation. Copying an existing value,
comparing values, and converting an immutable scalar out to its primitive are
allowed. Contextual comparison literals and switch cases observe a representation;
an explicit raw conversion inside a comparison still requires construction.
Reading an existing typed constant, local or imported, is a copy. Deriving a new
typed constant with an operator is construction. An untyped constant passed as a
domain value still needs construction.
Explicit range assignments are checked against the yielded types, including in
generic code when the constraint fixes those types. Integer ranges that can
iterate synthesize new values and require construction permission when the
iteration variable has a protected type. A contextual constant bound is checked
through the iteration binding. An explicit conversion in the bound is checked
at the conversion. Map assignments and `delete` check implicit construction
of the key.
Channel sends and appended values follow ordinary transfer checks, including
multiple results passed to `append`. Constrained callbacks and composite
literals use their common signature or element types. Exact constraints
retain the construction and zero-value policies of the constrained type.
Writing through an embedded field or exposing a pointer to it requires
permission from its protected owners. Replacing an existing nested value
requires permission from its enclosing owners. Returning a protected pointer
field, a pointer read from a protected collection, a map field, or a slice
with accessible backing storage also exposes the representation.
A copied array or struct can expose protected contents when it retains
mutable references, including when the copy dereferences a protected pointer.
Returns, stores into global or caller-reachable storage, and channel sends
check exposed storage through interface
conversions, `new(value)` initializers, and members of aggregate literals.
A store into a field of a package variable uses the same root as a retaining
helper. Replacing a field of an ordinary by-value parameter stays local.
An opaque callback or a helper with a
retention summary can expose storage through its arguments. A reference field
selected through a shallow struct conversion retains its owner. Scalar field
reads and detached copies of scalar elements preserve encapsulation.
Straight-line local bindings retain the owner of a pointer, slice, or map
through boxing, copies of protected interface fields or elements, pointer
dereferences that copy another pointer, and conversions that keep the same
pointee. Comma-ok map lookups and assertions
of local interfaces or protected interface fields can also retain the owner.
A successful assertion to another interface preserves the boxed owner.
A binding retains its owner even inside an approved constructor. Writes
and exposures check permission at their use site.
A named result retains its owner at a bare return. A bare block can rebind an
outer variable. An `if` branch sees bindings from its initializer and its own
assignments. A reachable branch can preserve a binding's owner for a later
write. A branch that returns or ends with the builtin `panic` contributes no
bindings after the `if`.
Switch and select clauses track local bindings independently and join the
owners from every continuing exit. A switch starts with the owners after its
initializer. It includes the no-match path when there is no default. A
constant case comparison can rule out a direct entry. Matching both values
of a boolean switch rules out the no-match path. A `fallthrough` carries
the current bindings to the next clause even when that clause cannot match
directly. Each select
clause starts with the incoming owners and applies its receive assignment
before checking the body. A blocked select contributes no exit. A `break`
carries the current bindings to the exit of its enclosing statement.
A type switch can give its case variable the guard operand's owner when the
case type can carry mutable references. A struct or array case copies the
local fields or slots and preserves the owner of references inside them.
Ordinary assertions and subsequent local copies can carry the same owner.
Returning the copy exposes any shared references that remain. A direct store
of fresh storage into a field or fixed slot of the copy clears that member's
owner on the path that performs the store. Earlier copies and untouched
members retain their own bindings.
Multi-type and default clauses can retain the owner through their interface
bindings.
A classic `for` initializer sees the incoming owners and can bind an alias
for use inside the loop. The first body entry sees that binding before the
post statement runs. Fallthrough and `continue` carry their bindings to the
post statement. A `return` ends its path at the function boundary. A `break`
contributes the bindings at the exit and bypasses the post statement. An
unconditional `for` reaches the following code through its breaks.
Ranging over a protected slice, map, array, or array pointer can bind its owner
to a pointer, slice, map, or interface iteration value inside the loop body.
Pointer and interface keys from a protected map can also carry its owner. A
range body can bind an outer variable to protected storage for later uses,
including through a `break` or a `continue` on the final iteration. Incoming
owners remain possible after the range because the loop can execute zero
iterations. Each specification in a local `var` group is bound before the
next initializer is checked. A single-use local closure invoked directly checks its captures at
the call. A closure that can escape checks direct operations in its body at
the literal. A direct call can also rebind a captured descriptor when the body
proves a straight-line replacement with fresh or protected storage.
Saving a pointer-receiver method value can implicitly take the address of a
protected field and uses the same exposure check. A pointer to a local slice
or map descriptor follows the descriptor's binding at the dereference or
handoff. If branches select different local descriptors, each retains its
own binding at the later dereference. If the pointer can point elsewhere,
rebinding through it preserves the prior owner of a named descriptor it can
skip. The same pointer and its direct copies see the replacement until
another write can reach a candidate. Pointer, slice, and map conversions
preserve the owner when they share the original storage. Converting between
pointer types with the same pointee preserves that pointee's construction
contract. Slice and map assertions also preserve ownership.
Pointer assertions preserve ownership when
the boxed source identifies it. The owner check covers constrained slice
views and exact generic pointers to protected arrays. A zero-capacity array
view, a direct length or capacity observation, and copying scalar elements
into another slice keep the array private. Converting a protected slice to a
nonempty array pointer exposes the same storage, including when a type
parameter can select that pointer type. Converting to an array value copies
the elements, including any references to protected contents. Converting a
pointer to a protected value to a type parameter that selects a raw pointer can expose its
representation. Rebinding a local to fresh storage
clears its prior owner.
Appending into reusable capacity can modify protected storage. A full slice
expression forces allocation when it leaves less spare capacity than the
append needs, including after a slice conversion or with a spread of known
length. An empty spread to `append` preserves the destination's owner.
A copy writes zero elements when either operand is provably empty. An empty
`clear` is a read-only use even when the array view has backing capacity.
A further slice of a zero-capacity view is still empty.
Copies and appends can retain pointers, slices, and maps from their elements,
including references inside arrays and structs. An append that reuses
backing also changes the slots visible through existing aliases. Read-only
slice views are allowed as inputs to `len` and as sources of scalar copies.
Simple generic helpers that convert a raw argument into a protected
type or return a nonzero struct literal of a type parameter are checked at
their instantiated calls, including imported helpers. Retained conversions and
literals use their instantiated targets even when the final result has another
type or is boxed into an interface. Field reads through conversions between
structs with the same layout and fixed reads from array literals retain their
sources. Tuple call results keep their sources through assignments and `var`
declarations. The call's argument expressions are checked independently.
The checks include constructions evaluated for sends, call arguments, panic
operands, and elements and fields of literals, including through a bounded
generic forwarding summary.
They also include conversions returned on a known
failure or absence path. Approved methods match the resolved method identity,
including aliases of instantiated receivers. Constructors retain responsibility
for validating their arguments.

All equivalent zero storage forms are allowed by `domainconstruct`: `var value T`,
`new(T)`, `T{}`, and scalar zero conversions. `domainzero` checks their consumption,
including successful returns; there is no syntax-only exception for an error
return. Scalar zero conversions also work when an exact constraint names the
domain type. Shared optionals, optional nil pointers, and type-only
`reflect.TypeOf` observations are allowed. `//domain:zero-valid` declares that zero supports ordinary domain use,
such as an empty `AliasSet`; other nonzero literals still require construction.

An approved constructor retains its construction permission when a `Must*`
helper calls it. A `nolint:domainconstruct` on a typed constant applies at
that declaration. Zero-value use and subsequent operations are checked
independently. See [Fixed values](../../server/docs/constructors.md#fixed-values).

### Serialization contracts

`domainserialization` checks nested protected values at recognized codec
calls and declared ports. It checks for an explicit codec declaration even
when a type implements an encoding interface or permits zero. See
[Domain serialization](../../server/docs/serialization.md) for choosing a
boundary representation.

```go
//domain:constructors NewResource ResourceFromSnapshot
//domain:serialization json
type Resource struct { /* private domain state */ }

//domain:snapshot
type ResourceSnapshot struct {
    Name string
    Children []ChildSnapshot
}
```

`domain:serialization` requires `domain:constructors` and accepts `json`,
`text`, and `sql` independently. The analyzer checks method signatures.
Use tests to establish the semantic contract for each codec. Construction,
mutation, and zero-value use remain subject to their own checks.
Declared decoding hooks receive construction permission for their receiver type
only, excluding nested closures. Child domain values still require their own
construction or restoration paths.

JSON requires pointer `UnmarshalJSON`. Composites also need a value encoding
hook (`MarshalJSON` or `MarshalText`). Text requires value `MarshalText` and
pointer `UnmarshalText`. SQL requires value `Value` and pointer `Scan`.
A decoder receiver can use an alias for a pointer to the enrolled type.
JSON map keys use the text contract by default. During default decoding, an
`UnmarshalText` hook enables decoder dispatch on the key, and
`UnmarshalJSON` takes precedence if both hooks are present.

`domain:snapshot` opts a declaration into recursive shape checks using the
[plain-data snapshot rules](../../server/docs/serialization.md#snapshots-and-persistence).
Snapshot fields are exported throughout nested DTOs. Supported standard
types such as `time.Time` retain their own representation.
Construction and zero-value checks use their own enrollment policy.

The analyzer recognizes the Go objects for JSON `Marshal`, `MarshalIndent`,
`Unmarshal`, `Encoder.Encode`, and `Decoder.Decode`, SQL `Row.Scan`/`Rows.Scan`,
SQL query/exec parameters and `Named`, and correctly shaped codec hooks on
protected receivers. An unrelated method called `Scan` is not a boundary.
Local SSA retains concrete interface payloads and variadic destinations when
their reaching definitions are known. An assertion to another interface can
retain a directly boxed payload that satisfies the asserted interface, including
after a conversion to a named interface.
Recursive type inspection finds domain members of ordinary envelopes,
including instantiated generic containers.

Declare other serialization APIs at their definitions:

```go
//domain:boundary json types=I,O
func RunActivity[I, O any](record Record, activity Activity[I, O], input I) (O, error)

type Execution[T any] interface {
    //domain:boundary json results=0
    AwaitResult(ctx context.Context) (T, error)
}

type scanner interface {
    //domain:boundary sql decode=dest
    Scan(dest ...any) error
}

//domain:boundary json encode=payload
func Send(payload any) error
```

Selectors are comma-separated lists. Use `types=` for function type parameters,
`encode=` and `decode=` for named parameters or a named method receiver, and
`results=` for zero-based payload result indices. Decoding requires exactly one
error result whose nil value means success. Put the directive on a function
or method declaration. A directive on a function-typed field is invalid.
The destination's declared type must be a pointer or interface. A generic
declaration such as `func Decode[T any](dst *T) error` supports `decode=dst`.
A bare type parameter as the destination type is outside this policy, including
`dst P` with a constraint such as `P ~*ID`.
Declarations on functions and interface methods travel across packages as
analysis facts. Declare the
contract on each shared or forwarding port while concrete payload types are
still visible. Blank identifiers cannot select a parameter or receiver.

Encoding inputs are valid-value consumers, so encoding an uninitialized domain
value still produces a `domainzero` finding. Standard JSON field encoding skips
an exact `json:"-"` field in a plain envelope. A tag like `json:"-,"` names the
field `-`. Declared custom boundaries check the whole selected payload,
including private fields. Default JSON object traversal applies the text codec
to map keys. Default JSON traversal of an empty array has no element codec
requirement. Decoding a short JSON array into a fixed array can zero trailing
slots without invoking their decoders. This clears required values in inline
fields and nested arrays, including fields tagged `json:"-"`. Use a checked
array decoder for those destinations.
Custom boundaries use their declared codec for the whole payload.
Types with custom JSON or text encoding hooks retain whole-value checks,
including when a pointer receiver can supply the hook. A field reached
through an embedded pointer is addressable even when the outer value is passed
by value. A concrete value boxed in an interface is unaddressable. A boxed
pointer still allows the encoder to use the pointee's pointer hook. A visible
field promoted from a protected embedded value also requires that owner's codec.
Default JSON decoding rejects promoted fields that would bypass the protected
embedded value's decoder. A decoder on the envelope controls its field selection.
An explicit promoted method call checks the selected receiver. Default field
selection follows the encoder's breadth-first embedding and tag rules when the
traversal completes within its budget. Boxed payloads in package initializers
and their closures are checked alongside function bodies. Field selectors and
constant array indexes can retain boxed payloads when the stored value is known,
including when selecting a field of an element from an array copy.
This includes values assigned to slots in a recognized fresh slice result or
written through a slice or pointer-to-array parameter.
Conversion between interface types preserves a known concrete payload. At an
encoder, a local merge can supply several payloads, including through a field
selected from a merged envelope. An interface assertion filters each concrete
candidate by its method set. A repeated check of an unchanged boolean can
exclude an incoming payload at a guarded encoder call.

Decoder destinations accept zero output storage. A parameter selected for both
encoding and decoding must already be valid. Native SQL `Scan` into a pointer
to an empty interface, including a defined empty interface, replaces the
current payload with the column value. After the error is checked, the analyzer
trusts a successfully decoded native root and its required members when the
runtime destination establishes the tracked type's policy and the outputs
considered together preserve it. A variadic slot can establish initialization
when it lies within the guaranteed argument length and its destination is
established. A possible write from a variadic slot can still invalidate an
earlier value when the spread length or the pointer in the slot varies.
A successful decode through an unresolved interface destination can also
invalidate an earlier value when that destination may reach its storage.
Later field writes can invalidate an earlier
whole-value decode or iterator initialization proof. Merged destinations
can establish a decode proof when they agree on the storage and runtime
pointer type. An overlapping write through a merged pointer or a
helper can invalidate the supplying slot's earlier origin. This includes
writes through pointer-slot addresses boxed in an interface, possible appends
to the slot's backing array, writes through a possibly aliasing borrowed
slice, and handoffs that can reassign a captured pointer slot. A selected
closure or a callee with a visible write through a published address can
replace a slice header or interface slot. For a
private slot, a helper that writes through
a disjoint argument or only reads the supplying slot can leave its origin
intact. The checker keeps tracking required fields in an ordinary envelope.
A custom `UnmarshalJSON` hook or a text decoder for quoted input can write
fields omitted by default JSON decoding, so its destination gets a whole-value
codec check. For a nested struct value, the decoder takes the address to find
a pointer-only hook when the struct type is named. Default JSON decoding can
replace a non-pointer or nil pointer payload in an empty interface. It can
follow an existing non-nil pointer in an interface or pointer slot. The checker
can retain a bounded set of pointers stored on different local branches as
possible write targets. The input `null` can clear an interface slot.
A defined pointer such as `type P *ID` can bypass a decoder declared on
`*ID` in default JSON decoding and in SQL `Row.Scan` and `Rows.Scan`. An ordinary
pointer and an alias for it retain the decoder, including when JSON decoding
reaches an ordinary inner pointer through another layer.
Default JSON decoding of a base64 string into a slice of protected byte values
can bypass the element decoder. Use a slice-level decoder that validates the
decoded values. A short JSON array also zeroes trailing slots in a Go array,
including an array field of a decoded struct, without calling their element
decoders. A default JSON decode can reuse a
slice's capacity and clear arrays or JSON-selected inline array fields in its
elements. When the slice header's backing is known, the overwrite check uses
the possible capacity range to find affected aliases. A checked array-level
decoder can validate that the input supplies every required slot.
Decoding through a raw representation or a different domain type's codec can
invalidate an earlier domain value even after the error check, including when
two compatible borrowed scalar pointers can alias. This also includes
possible overlap at dynamic indices and writes to protected fields or nested
array slots. An initialization proof requires an exact path to the destination.
Scanning a primitive and converting it to a domain value still requires a
constructor.

This is bounded static checking, not whole-program reflection or byte-buffer
provenance analysis. Opaque interface payloads, indirect function dispatch, and
unknown storage origins can hide types. A narrow, explained
`nolint:domainserialization` remains available for an exceptional representation;
do not grant a type an untested codec contract to suppress findings.

### Diagnostic format

All three analyzers use the shared [`diagnostic.Finding`](diagnostic/diagnostic.go)
model. A readable summary leads, followed by labeled records without column
padding. For example:

```text
return may produce an empty domain.ResourceID; empty values are invalid
  | rule: domainzero.invalid-zero; certainty: possible; reason: input-may-be-zero
  | operation: return; value: "s.Name"; type: "github.com/stolostron/ocm-fleet/server/internal/domain.ResourceID"; path: ""
  | source: s.Name enters this method as a plain string ("agent.go", line 101, column 7)
  | conversion: domain.ResourceID(s.Name) changes the type without validation ("agent.go", line 105, column 26)
  | use: return ("agent.go", line 105, column 2)
```

The `|` delimiter preserves record boundaries when editors collapse whitespace.
Metadata strings and filenames use JSON quoting without HTML escaping, so Go
expressions such as `&m` stay readable. Pipes within quoted strings remain
escaped. Provenance explanations escape backslashes, pipes, and newlines.
Human summaries use short package-qualified type names; metadata retains import
paths to distinguish identically named types.

The audit decodes these explicit fields rather than classifying English text:

| Field               | Meaning                                                                                                                                 |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| `Rule`              | Stable namespaced identifier, such as `domainzero.invalid-zero`, `domainzero.zero-comparison`, or `domainconstruct.constructor-bypass`. |
| `Certainty`         | Confidence in the reported rule violation: `known` when established, `possible` when uncertain values or control flow may violate it.   |
| `Operation`         | Stable use or operation code, such as `return`, `argument`, `variadic-argument`, `receiver`, or `comparison`.                           |
| `Value`             | Source expression when known, such as `s.Name`.                                                                                         |
| `Type`              | Full identity of the affected domain type.                                                                                              |
| `Path`              | Member path through struct fields and collection elements, such as `Reports[0].ID`; empty at its root.                                  |
| `Reason`            | Stable source or contract code, independent of certainty and wording.                                                                   |
| `Pos`, `Provenance` | Primary location and ordered steps with stable kinds, locations, and explanations.                                                      |

Certainty applies to the reported rule across all three analyzers. Constructor bypasses,
zero comparisons, and policy violations are `known`; this does not claim that a
literal is invalid or that a compared operand is zero. Invalid-zero findings use
`known` when zero is established and `possible` when the available flow evidence
permits zero.

`input-may-be-zero` means an unvalidated input or raw result can contain zero;
giving it a domain type through conversion does not establish otherwise. Other
reasons distinguish `zero-value`, `source-permits-zero`,
`conversion-may-produce-zero`, `unchecked-error`, unchecked map/receive/assertion
results, `zero-initialized-storage`, `cleared-element`, and `merged-zero`.
A known zero has a merged reason when incoming paths establish zero for
different reasons. The retained source identifies evidence from one path.
The source expression and path within the consumed value are separate.
`s.Name` and `ids[i]` can produce scalar IDs with empty paths.

Source names come from declarations and expressions, never compiler temporary
names or allocation comments. Storage without a variable is described in
provenance, for example `assign to composite literal at path val.Deployment.name`.
Its `Value` can retain the source literal; descriptions are never substituted
for source expressions. If lowering loses the expression, `Value` stays empty.
An aggregate zero is not called `nil`, and a symbolic member index belongs in a
path description rather than an invented expression. Mutation steps use the
same source resolver for dynamic callees, with `anonymous function` or `call`
when a source name is unavailable.

Uncertainty preserves the reason for the zero concern. A branch or unknown
mutation can change certainty from `known` to `possible`; it does not replace
the source reason. Mutation provenance states what may change and which
guarantee remains unproven. For example:

```text
argument may contain an empty domain.ResourceName at path [0]; empty values are invalid
  | rule: domainzero.invalid-zero; certainty: possible; reason: zero-initialized-storage
  | operation: argument; value: "names"; type: "github.com/stolostron/ocm-fleet/server/internal/domain.ResourceName"; path: "[0]"
  | source: collection contains zero-initialized elements ("service.go", line 20, column 15)
  | mutation: ReplaceBatch may modify collection elements; nonzero initialization afterward is unproven ("service.go", line 25, column 2)
  | use: argument ("service.go", line 26, column 12)
```

This means the call may have initialized the elements, but the checker cannot
establish that it did. Unknown mutation alone does not create a zero concern
for a trusted domain value or an initialized collection. Raw output storage
still lacks that domain contract, and proven zero writes remain evidence of zero.

Use labels describe the source operation. Struct fields and collection elements
use the neutral phrase `at path`, for example `ID`, `[1]`, or `Reports[0].ID`.
The structured record uses `Path` (rendered as `path`) for both. An empty path
identifies the consumed value itself.

For an individual variadic argument, operation is `variadic-argument` and the
path is relative to that argument. The compiler's packing index is removed;
real indexes inside an argument remain. A slice passed with an ellipsis is a
container argument, so its element path remains intact. For example, given
`logValues(string, ...any)`:

| Source use                                                    | Operation           | Path     | Summary subject   |
| ------------------------------------------------------------- | ------------------- | -------- | ----------------- |
| `accept(id)`                                                  | `argument`          | empty    | argument          |
| `accept(request)` with an invalid `request.ID`                | `argument`          | `ID`     | argument          |
| `accept(ids)` with an invalid `ids[1]`                        | `argument`          | `[1]`    | argument          |
| `logValues("id", id)`                                         | `variadic-argument` | empty    | variadic argument |
| `logValues("items", reports)` with an invalid `reports[0].ID` | `variadic-argument` | `[0].ID` | variadic argument |
| `logValues("items", args...)` with an invalid `args[1]`       | `argument`          | `[1]`    | argument          |

The highlighted source argument identifies which variadic argument is affected.
Receiver labels apply to method receivers, including method expressions,
interface dispatch, and bound methods. Append arguments, copy sources, and
slice elements after clear have distinct labels. Return values, assignments,
map keys and values, operands, conversions, and channel sends retain their own
operation labels. The use provenance record carries the same operation code
as the diagnostic.

Source positions and labels are resolved together, only after deduplication.
At calls, the primary position identifies the source argument or receiver,
including individual arguments packed into a variadic slice. When a tuple
call supplies the variadic arguments, the position identifies the tuple call
and the path retains the packed slot. Calls without matching source syntax
retain their instruction position. The editor adapter
sends file, line, and column; the Go extension chooses the underline's length
because that protocol has no end position.

Native Go analysis retains the rule in `Diagnostic.Category` and provenance in
`Diagnostic.Related`. The golangci-lint adapter groups provenance into the same
message because upstream discards categories and emits related locations as
independent findings. Audit JSON retains the complete model, including the final
use step. Its `Category` field is a convenience derived from rule and certainty;
consumers should use the explicit fields for decisions.

### Zero-value flow

`domainzero` uses the construction type policies. It rejects a
`//domain:zero-valid` struct or nonempty array whose required values
recursively contain an invalid zero. Absent optionals, nil optional pointers, and empty
containers are valid in those checks. See
[Zero values and optionality](../../server/docs/domain.md#zero-values-and-optionality)
for deciding when to accept zero and how to represent absence.

Temporary storage such as `var value ResourceID` is allowed. The checker follows
local assignments, branches, copies, struct fields, and allocated pointers to
report invalid zeros reaching arguments, receivers (including bound methods),
successful results, conversions, comparisons, map keys and writes, and channel
sends and receives, including `select`. Boxing into an interface preserves the
value's origin until consumption; storing an inert error payload in an interface
is allowed. Inspecting its type with `reflect.TypeOf` is allowed. For example:

```go
var id ResourceID
consume(id) // Invalid: the required value was never initialized.

id, err := NewResourceID(raw)
if err != nil {
    return "", err // The payload is inert on this failure path.
}
consume(id) // Construction succeeded; no IsZero check is needed.
```

Findings distinguish a **known zero** from a **possible zero**, such as a raw
output that may or may not have been written. Related locations describe its
source, mutation, conversion, assignment, field projection, branch, and use as
available. Source names retain field paths, such as `s.Name` or
`input.Metadata.Name`. Traces are bounded and identify the supported evidence,
rather than every execution path. Construction and zero-flow findings remain independent,
including when they share a location. The shared configuration preserves multiple
findings on one line.

Comparing an invalid-zero domain type to zero is a separate convention finding,
even when the operand is trusted valid. This includes `id == ""`, named zero
constants, zero switch cases, and direct `string(id) == ""` or `len(id) == 0`
checks. Required values should establish validity through construction or checked
decoding. Remove redundant checks when that contract holds, repair a broken
construction or decoding boundary, or represent absence explicitly. Primitive DTO
checks, valid-zero types, nil pointer comparisons, and an approved constructor
inspecting its own representation are allowed. An absence guard does not replace
a constructor's full invariant checks. Narrowing conversions such as
`uint8(id) == 0` are ordinary representation tests: they can be true for a valid,
nonzero value and are not treated as checks for an absent domain value.

A successful scalar field guard still establishes a nonzero fact for zero-flow
analysis. That fact follows the exact field through aggregate returns and copies
when the storage is unchanged at the copy or use point. Writes to the field or
its containing value, possible alias writes, mutating calls, and deferred effects
prevent reuse unless the existing analysis proves they leave it unchanged. A
copy retains the state at its read point; checking a later version of its source
does not validate an earlier zero copy. This uses the same unchanged-storage
proof as repeated scalar reads. Construction, serialization, and zero-comparison
findings remain independent: nonzero does not establish all domain invariants.

Results paired with errors need a successful check of each error status before
use. Forwarding the result with its matching statuses is also allowed. This includes pointer results:
`nil` remains valid optional absence, but a failed result may instead contain a
non-nil pointer to an invalid value. Interface results retain concrete payload
types visible in the producing function, including across packages. Directly
returned empty slice literals and typed nil slices have no element payload
on failure. A wrapper
that returns a new known error can carry a previously successful boxed type
into its failure result. Generic wrappers retain a bound payload's failure
source when forwarding its matching error, including with named returns.
Checking the error makes successful values usable
without defensive validation, subject to any declared presence guard.

A checked failure can establish a known zero when the concrete scalar
constructor visibly returns zero on every failure path. A visible call
that could overwrite the projected zero through a compatible borrowed pointer
weakens that evidence. This includes pointers packed into variadic arguments
and calls evaluated inside a comparison or unary expression. For a mutating
variadic spread with unresolved elements, compatible pointer projections can
lose their definite-zero proof. Read-only variadic calls and direct writes
to independent allocations preserve the earlier fact. A loop-carried error
can describe an earlier iteration. A guard on the current iteration's error
leaves the earlier status and the invalidity of its return uncertain.

An API returning `(T, bool)` or `(T, bool, error)` can declare boolean presence:

```go
type ResourceLookup interface {
    // Lookup returns the resource's ID, if present.
    //
    //domain:presence
    Lookup(name string) (ResourceID, bool, error)
}
```

`//domain:presence` takes no arguments and applies only to those two result
shapes. The checker recognizes established presence and error guards, or
forwarding the value with its matching indicators. Valid-zero types retain
their valid zeros. On an inactive path the analysis can preserve the payload
through boxing or pointer storage.

If dropping presence allows `zero, nil` to escape a concrete `(ID, error)`
wrapper, report at its return. A caller that checks the wrapper's error can
rely on its successful-result contract. Report the lost guard once. If the
policy first becomes known at a generic call such as `drop[ID](...)`, report
there. A generic relay carries that obligation to the first concrete
instantiation through direct returns, local assignments, and named returns.
The finding identifies the affected result field when a wrapper uses a
struct literal or writes fields of a known local struct. A local copy keeps
the association, and replacing the field updates it. Copying a status to a
local of the same type preserves its association with the payload until the
copy is overwritten. Boxing a boolean presence flag into an interface loses
the presence proof because the interface is non-nil for either boolean value.
A caller that independently ignores its own required status still gets a
finding at use.
A wrapper forwarding absence must declare
`//domain:presence` on its own outward declaration and forward the matching
payload, presence flag and error, when present.

Facts follow the declaration across packages and statically resolved calls,
including method values and expressions. Each interface method and concrete
function or method supplies its own fact. Invalid signatures, duplicate markers,
marker arguments, and directives on function-typed fields produce
`domainzero.invalid-presence-policy` findings, including in packages without
protected types. The contract applies to the
annotated results. Arbitrary parameters and separately stored fields use
ordinary flow analysis.

#### Shared optional storage

The analyzer explicitly recognizes
`github.com/stolostron/ocm-fleet/server/pkg/optional.Optional[T]`. Its absent zero
is valid storage, including in fields, arrays, slices, and map values. Type and
import aliases retain that identity. An unrelated type with the same name,
representation, or methods receives ordinary analysis; a separately defined
type does not acquire this contract merely by sharing Optional's underlying
representation.

`optional.Some(value)` consumes an already-valid T. The ordinary construction
and zero rules still check its argument, including known imported generic
factories that manufacture a present zero or convert raw input into T. This is
not a blanket exemption for the payload or its constructors.

`Get() (T, bool)` uses its declared `domain:presence` contract. Check its bool
before consuming a T whose zero is invalid, or forward the pair through another
declared presence API. Get returns exactly zero T on absence, so payloads with
valid zeros, such as nil pointers and empty slices, retain that validity. Error
guards on other APIs remain independent. When a helper's summary establishes
absence on every error return, a wrapper can forward the Optional after
discarding that error. `Get` still requires its presence check. Tests exercise
the shared implementation across packages.

The analyzer has limited visibility into later writes through pointers and
slice backing storage in generic wrappers. See
[Field access and getters](../../server/docs/domain.md#field-access-and-getters)
for ownership rules.

Optional has no native JSON, text, or SQL serialization contract. Encoding its
private fields would lose its value and presence; serialization boundaries
report this even when T itself is serializable. The snapshot checker also
checks T inside Optional.

No general optional-type registration directive, arbitrary field relationship,
or separate presence-method/unchecked-getter correlation is inferred.

Boolean comparisons retain their relationships, including repeated reads of
unchanged table fields and `wantErr` assertions followed by a terminating testing
call. A call through `testing.TB` establishes termination when it resolves to a
standard concrete testing type. Returns inside iterator range loops follow the same
result/error rules as ordinary returns.

Outside a declared absence path, a zero payload requires a provably non-nil error.
The checker recognizes branch
conditions, `errors.New`, `fmt.Errorf`, and `errors.Join` when local argument
contents establish its nilness. A non-nil element proves a non-nil join when
the slice includes that element on every path and later writes preserve it.
Writes to disjoint fields leave that proof intact.
An earlier iteration can supply writes to the slice, while its loop-local
length may differ from the observed slice length.
The checker infers non-nil package sentinels from their initialization and
checks for writes and address escapes, including implicit
address-taking by pointer methods. Reassigning or exposing an imported sentinel's
address is a diagnostic. The checker also infers small error wrappers from their
bodies, including nil-preserving wrappers, and carries their
contracts across packages. A simple generic error fallback can retain exact
nilness at instantiation. Converting a slice to a string can produce an empty
string even when the slice is nonnil. Boxing the zero of a concrete pointer
type produces a non-nil error, while the zero of an interface type stays nil. Names such as
`ErrMissing` or `TerminalError` grant no exemption. Observing a context's
`Done` receive establishes the failure contract of its later `Err()` or
`context.Cause`, including a statically bound `Done` method value. The
checker can follow small, statically ordered sequences of defers in reverse
registration order. Across blocks it can follow a single nonrepeating
registration or a definite registration followed by one provably later
registration. Each supported conditional defer is checked on paths where its
registration executes. Values, including keys passed to deferred `delete`, are
captured at registration. Cleanup checks run on normal returns, explicit
panics, and recognized `testing.TB` exits. A panic payload consumes its value.
`os.Exit` terminates the process before deferred calls run.
Best-effort cleanup analysis can observe deferred reference operands after
evaluation of the payload and earlier cleanup effects.
A reachable conditional write of a known zero can
make a value possibly zero. Map lookups, channel receives, and comma-ok type
assertions need their successful `ok` check when they can otherwise introduce
an invalid zero. An `ok` check establishes presence for map lookups and open
channel receives. A known type mismatch in a comma-ok assertion contributes
the zero of the asserted type. An assertion to a raw type still needs a
validity check before conversion to a domain type, including at a constructor's
return.

A checked or forwarded error can retain its original result guard through local
branch merges. For example, `if err != nil { err = fmt.Errorf("lookup: %w", err) }`
preserves the implication that a nil forwarded error means the original error
was nil. The checker examines feasible incoming paths using existing non-nil
error contracts; it does not require an early return or a particular wrapper
name. Clearing an error, replacing it with an unrelated possibly-nil error, or
calling a wrapper that might swallow it establishes no such implication.
An independent error can make a boxed payload subject to the wrapper's
failure contract. Direct tuple forwarding and unchanged bindings from the
same call preserve the producer's payload and status relationship.
Generic wrappers retain that relationship for assignments in `if` initializers.
A slice's non-nilness says nothing about the contents copied by a slice-to-array
conversion. Boxing the array into an `error` interface creates a non-nil
interface even when the array is zero.
Range assignments of concrete values into interface variables retain the
iteration type and any incoming types that can survive an empty loop.
Presence checks remain independent. This proof has a bounded path budget and
does not infer relationships through loop-carried errors or mutable fields;
an incomplete proof retains the warning.

Arrays and slices retain element initialization state. The checker catches
omitted array elements, unfilled `make` slots, zero elements passed through
interfaces or variadic arguments, and invalid contents after `clear`, a partial
`copy`, or an append into the same backing array. It accepts initialized
individual slots, slice views, complete copies, append-based construction,
and complete sequential fills using `range` or an
index from zero to the length. With an unresolved index and several accessible
elements, a zero found in the range supplies a possible zero at the read. An
exact index, including one fixed by a guard, uses the selected slot's evidence.
A fill must assign every element on every back
edge; a `continue` that skips an assignment or a `break` does not establish that
contract. A complete fill also requires stable backing storage. Channels and
recognized synchronization operations, including `sync.Once.Do`, `sync.Map`
reads, `sync.Locker.Lock`, `sync.Pool.Get`, successful mutex lock attempts,
atomic loads, and atomic read-modify-write operations, can expose a write from
another owner when a visible launch or handoff can reach that storage.
Borrowed storage and private queues used only for local sends and receives
need independent evidence of a writer.
Publication includes a helper that stores the view in a global or an insertion
as a key or value into a map that can be global or borrowed. Copying a
caller-owned struct can retain a borrowed map field. Stores through
global slice headers and borrowed pointers can also publish a view, including
when an interface assertion supplies the borrowed pointer. A later write
through a named global view is limited to the overlap of the callee's indexes
and the published view's capacity. The global slot can be a field, and a
definite replacement of that slot cuts the route to the old backing storage.
A visible writer can invalidate earlier
writes to collection slots, a guarded read, pre-handoff `errors.Join` contents,
or an iterator flag's earlier initialization. A previously stored invalid
boxed value can still reach a use after synchronization with possible certainty
when the storage could change.
Later writes can reestablish validity in slots they
replace. Guarded lengths and exact offsets narrow the backing range affected
by a copy or clear. A guard that establishes a nil or zero-length destination
proves that a copy or clear writes nothing. Writes through `copy`, `clear`, or
an in-place `append` check for invalid elements after the backing storage is
shared. An allocating append places the added elements in new storage. A clear
replaces the prior values in slots it definitely covers, including boxed
payloads replaced with nil interfaces. A definite clear or a transfer of
proven zero scalar elements into a fixed array range can invalidate evidence
that the containing value is nonzero. Transfers include a `copy` or an append
that reuses the backing array. A local branch can select the destination of
these writes, including on a path that continues past an unrelated early return.
A fixed range cleared by every feasible destination replaces earlier values
in that range, including boxed payloads.
A zero written on one feasible branch is possible at a later
use, and an independent disjoint slot keeps its prior evidence.
A reslice with a variable low bound and a known high bound can expose
unfilled slots past the original length, up to that high bound.
A slice-to-array pointer exposes the converted prefix. An array value records
the elements at the copy, including when a later write changes the original
slice. A copy whose source length varies replaces earlier values only in the
prefix written by every feasible source, including direct branch joins and
summarized slice allocations. A destination sized from an incoming slice
field is fully filled by a copy from the same field when its descriptor stays
unchanged. Saving the descriptor before a field rebind retains the old backing,
including writes through other views of that backing. A shifted copy with
unresolved offset can contribute a possible zero from the reachable source
range. A field written by a copy or by append into spare capacity is traced
to its source at the write.
A dynamic append bound can leave spare capacity and possibly overwrite the
original slice.
A full slice with equal high and maximum bounds leaves no spare capacity.
An append with an uncertain source length can also write into available spare
capacity. When reuse and allocation are both possible, the checker observes
the copied prefix and added values at the
append and checks shared storage at the later use. Only guaranteed writes
establish initialization on the original storage.
An allocating append provides a minimum capacity equal to its result length.
A subsequent append into a shortened view can therefore prove an overwrite,
even when the exact capacity is unknown.
Storage reached through references in copied, appended, or loop-filled elements
is observed at the use. Known source and destination bounds limit which slots
can transfer a reference. A copy can still transfer references when both
lengths are unknown or its source starts at a dynamic offset. When an append
allocates, the checker observes the copied references at the append and follows
them at their later use.
Reference-typed results of a call, including individual results of a tuple,
can share storage with arguments and closure captures. Reference-valued
assertions, indexed slice loads, and local map lookups and ranges can
preserve that reachability, including through named map conversions.
Best-effort receive tracking can follow visible sends through directional
channel aliases and `select` cases. It can also use bounded summaries of
preceding calls that reach both the container and the stored reference.
Direct local pointer slots can retain possible origins from multiple branches
for mutation checks. Exact indexed reads,
including indices fixed by a guard, check the selected field or converted type.
With a fixed view and an unresolved index, a projected read checks that field
across the accessible elements within the flow budget.
A scalar conversion at an unresolved index checks the possible elements
against the result type when the representation matches. Collection reads
also check the field written at a dynamic index. A read
through a pointer copied from a local field checks the original pointee at
the time of the dereference. Successive pointer merges can inspect the
selected pointee at the load when the merges have supported uses. A store
through a branch-selected pointer checks the assigned value when an incoming
address can refer to caller-owned storage. Collection history accounts for
possible invalid stores through resolved alternatives of an element address.
Stores through a pointer loaded from a parameter or global slot check the
assigned value. Indexed stores also check it when a slice can refer to global
or borrowed storage, including through a branch merge. Stores to
a local slot also check the value after its address has been published. A pointer
asserted from an interface retains its directly known storage. Stores through
assertions with an unknown origin check the assigned value.
Stores treat a pointer or slice result as fresh once its allocation and
successful return are established. Collection builtins use the same slice proof.
Parsing each element and checking its error before continuing is supported, including
assigning the result to its slot before checking the error.
Map writes check both keys and values; missing reads still need `ok` when zero
is invalid. Element tracking uses ranges rather than expanding large arrays.
Local and imported helper contracts preserve a returned slice's length when
its body establishes a stable parameter or constant length. Length bounds that
hold only on success require the caller to establish the corresponding error
or presence check. A header fact established across all return paths applies
regardless of status. A direct header assignment can establish a replacement
length when it precedes every return. Element writes and unrelated cursor
updates preserve the existing length. Conditional allocation, header
reassignment, address escapes, captured headers, and deferred recovery can
defeat an exact length proof.

Generic helper summaries retain zero factories, empty generic struct literals,
`*new(T)`, fresh `new(T)` and `make([]T, n)` results, simple struct construction,
and forwarding until the call provides concrete types. A wrapper that discards an error can expose a known
zero result from the failed call. Passing a returned tuple as separate call
arguments retains the possible failure payload in each forwarded operand.
Explicit generic conversions and literals still require the constructor,
including when a helper returns an error or boxes the constructed value as `error`.
For a directly assigned value and error pair, a path where the matching error is known non-nil uses
the known failure source. Reassigning either binding ends that relationship.
The instantiated type determines whether a zero result is usable. Required
domain values must be initialized before use.
A known fractional argument can truncate to zero at a generic integer
conversion. An empty byte or rune slice produces an empty string through a generic
conversion. A generic helper reading a scalar field through a pointer
argument observes the field at the call site when the result has the same
representation. Local and imported helpers receive the same checks. A constructor
may inspect its own representation while building a value. Successful returns
still require valid results.

The analysis is local, not a proof for every Go program. Domain-typed parameters
and successful opaque domain results are trusted according to their types;
raw parameters and results may still be zero when converted to a domain type.
Map entries and runes read from ranges also follow the rules for raw values.
A source domain type that permits zero does not establish a nonzero contract
when converted to a different type.
Checking a primitive for nonzero can remove that particular zero uncertainty,
but the construction rule still requires its other invariants to be established.
Numeric negation preserves a nonzero proof for its operand.
A substring can be empty even when its input is nonempty. The checker uses
fixed bounds and comparisons on the current path to check the result length.
Supported helper summaries retain the known origins described above. Taking a
value's address can invalidate its inferred origin, including when calling a
promoted pointer method implicitly takes the address. The checker does not
prove arbitrary callee effects, global mutable storage, concurrent mutation,
arbitrary callback execution, complex loop correlations, generic transformations,
or writes through reflection. Dynamic slice offsets can require checking a
broader backing range than the program uses. Unknown interface payloads and
unsupported helper bodies can lose provenance; absence of a finding is not a
validity proof. A call that can reach a local through an output pointer, boxed
interface, stored callback, or references in a collection changes
a previous known zero into a possible zero, retaining its source reason and
provenance. This is general mutation tracking, including unrecognized output
APIs; it does not prove a callback ran or initialized the value. Recognized
decoding boundaries add the checked native-root initialization contract
described above. Small body summaries establish read-only use or a definite
scalar write and are shared across packages. A subsequent channel send,
receive, or range can invalidate a definite write summary. A range over a
function invokes the iterator and can also invalidate that summary.
Writes to package-level fields and pointer targets can restrict a summary to
private storage when a borrowed argument could alias the package storage. A
`clear`, `copy`, or `append` using package storage as its destination can
restrict the summary in the same way.
Unsupported bodies remain
possible mutations; the checker does not recursively analyze a whole call graph.
When summarized writes reach the same known scalar slot, the last write supplies
the state. A summarized zero write through a pointer to a specific element
can invalidate a collection read that includes that element. Writes through
an unresolved index can affect multiple slots.
A zero written through another direct scalar pointer parameter can
invalidate the earlier value when the two parameters may alias.
A protected struct's nonzero proof accounts for intervening field writes.
An overwrite can invalidate an earlier field or whole-value proof,
including one established by a collection write, a generic pointer initializer,
or an opaque pointer factory. Successful
default JSON decoding into raw scalar field storage can invalidate an earlier
write to that field. When default JSON reuses slice backing storage, the
array-clearing check follows the field being read.
Compiler-generated iterator yields have a bounded local summary for paired
returns and initialization proved by a checked flag. The flag must describe the
current invocation when the iterator runs in a loop. The proof requires the
yield to control the flag. The iterator and the yield's other captures must
leave the paired storage outside their reach. A visible route from the iterator
to a previously published flag can invalidate a later reset. Ordinary callbacks use
the general mutation rules. Copies made before mutation retain their state, and
a later explicit zero assignment remains invalid. Length relationships beyond the
simple helper contracts above are not inferred. Error factories whose non-nil
contract cannot be derived can produce uncertain findings.

For a justified case beyond these limits, use a narrow `nolint:domainzero` with
a local explanation of how initialization or the error contract is guaranteed.
Prefer teaching the checker a recurring ordinary Go pattern to adding repeated
suppressions. Do not mark a type `zero-valid` to silence an analysis limitation,
and do not add defensive `IsZero()` checks to work around it. Tests need the same
justification as production code.

### Analysis performance

Branch facts stay independent for each path. Alternative tracing stops once
later paths cannot change the selected finding, its certainty, or its provenance.
Local slice ownership retains a bounded set of reaching views. A truncated
join can preserve possible ownership from a visible view.
Contract inference limits branch work, recursive source paths, and convergence
rounds. Nested substitutions share a work budget and caps apply to the expanded
facts before export. Independent facts can settle while unresolved contracts
continue to converge. SSA queries share a work budget across paths, field
traversals, and related lookups. Slice view lookups through alternative helper
results share that budget. Collection reference scans charge each instruction
they inspect. An incomplete reachability scan limits what the analyzer can
prove and supplies no new zero evidence.
A boxed serialization walk stops visiting fields at its limit.
Sparse `errors.Join` writes also charge for
the ranges that must be merged. A return gets a fresh proof budget for its
payload after checking status. Later call arguments and return results share
a small additional allowance after the applicable budget is exhausted. A
boxed scalar zero can use that allowance if its check runs out of work while
unpacking the interface.
Each operand retains the certainty established with its own allowance. Direct
scalar zeros can still be checked in call arguments, map values, or return
results after those limits.
When the collection budget runs out, a guaranteed slot of a `make`-backed
slice can produce a possible zero finding if the backing has no indexed
writes. An incomplete proof leaves unknown state and can miss other cases.
Completed type, reference, and boxed-value traversals can reuse results at the
same observation point. A query with a different set of facts analyzes that
state independently.
Boolean refinement uses a per-function comparison index, and mutation
reachability is reused for the same call, storage field, range, and flow point;
neither shortcut caches assumptions from a different branch.
Storage read locations and positions are memoized from immutable SSA; their
truth and unchanged-storage proofs remain specific to each branch and observation.

Argument and receiver positions are resolved only after a finding survives
deduplication. They share the per-position expression cache used for diagnostic
text, so position mapping adds no syntax lookups to calls without findings.

For fields whose zero is valid, a store index can avoid tracing every path when
all assignments preserve that zero, including field copies. The proof includes
writes after the read and falls back to normal flow analysis for overlapping
collection copies or appends, cycles, unresolved origins, generic factory
summaries, and explicit payloads. Required domain fields and boxed invalid
values retain their usual checks.

The analyzer tests include real SSA fixtures, allocation regression checks, and
benchmarks for branch joins, optional fields, boolean refinement, and repeated
mutation queries. Compare fresh golangci-lint caches with a warm compiler cache
when measuring analyzer changes. Check both findings and provenance against a
baseline; an unchanged lint run mostly measures upstream cache and package
loading costs.

Accept a simpler implementation with flat timings when it preserves in-scope
findings and clean uses and adds no warnings to the real enrolled corpus.
Reject regressions on in-scope code regardless of speed. If a cut adds
**possible** findings on real code solely because out-of-scope precision was
lost, identify the affected uses and require a repeatable end-to-end latency
gain worth that diagnostic cost. Pair baseline and candidate runs on the same
corpus and toolchain with Nx caching bypassed, fresh linter caches and a warm
compiler cache. Alternate run order and compare the median and spread. Use
microbenchmarks to explain a change and the representative audit to measure
the trade-off.

## Why a dedicated module

This keeps the complete linter dependency graph and source checksums reviewable
in `go.mod` and `go.sum`, without changing application dependencies. Nx selects
the exact compiler from the `toolchain` directive and builds the executable
locally. Public module downloads use Go's checksum database by default. Checksums
establish consistent source identity; they do not certify that code is safe or
provide signed build provenance.

The [tooling module](go.mod) pins its build compiler independently of the
[server module](../../server/go.mod). Keep compiler upgrades separate from
analyzer changes and check compatibility with the [CodeQL build](../../.github/workflows/codeql.yml)
when raising the minimum.

At startup, the custom executable sets `GOTOOLCHAIN` to its build compiler's
version for its own Go subprocesses. This also covers config checks outside a
Go module. A newer host Go can otherwise select a newer standard library that
the linter cannot parse. The version comes from the executable, so there is no
second compiler pin to maintain. This overrides ambient `GOTOOLCHAIN` for the
linter only; application builds and tests keep their own Go environment. Modules
requiring a newer Go version still fail until the linter's compiler is upgraded
explicitly.

We considered these alternatives:

- **Upstream release binaries with our archive hashes:** fast setup and upstream's
  release build, but adding analyzers would require a custom executable. We would
  also keep maintaining a platform-specific installer and hash updater.
- **Versioned `go install`:** convenient for the upstream executable, but it
  ignores our local module files and does not compile in our analyzers.
- **`golangci-lint custom`:** the documented automatic module-plugin builder.
  It clones a release tag and resolves the combined dependencies in a temporary
  checkout. Our bootstrap binary hashes would not pin that checkout, and the
  combined dependency files would not be committed for review.
- **Go `.so` plugins:** require matching build environments and CGO. Upstream
  recommends the Module Plugin System instead.

Our small executable wrapper can host that recommended module-plugin API,
similar to Kubernetes. The cost is maintaining the wrapper, reviewing dependency
changes, and a slower first build. Go and Nx caches make subsequent builds cheap.
See [upstream plugin guidance](https://golangci-lint.run/docs/plugins/module-plugins/),
[the automatic builder](https://github.com/golangci/golangci-lint/blob/v2.15.0/pkg/commands/internal/builder.go),
and [Kubernetes' tools module](https://github.com/kubernetes/kubernetes/tree/master/hack/tools/golangci-lint).

## Working with the tool

Run these from the repository root:

```sh
npx nx run ocm-fleet:verify:go
npx nx run ocm-fleet:fmt:go
npx nx run ocm-fleet:fix:go
npx nx run ocm-fleet:lint:go

# Use the per-project targets and standard Nx project selection:
npx nx run server:fix
npx nx run-many --targets=fix --projects=server,deploy-aio
npx nx run go-lint-tool:fix

# Tool development and updates:
npx nx run ocm-fleet:setup:golangci-lint
npx nx run ocm-fleet:test:golangci-lint-module
npx nx run ocm-fleet:lint:golangci-lint
npx nx run ocm-fleet:test:golangci-lint-config
npx nx run ocm-fleet:test:go-quality
npx nx run ocm-fleet:update:golangci-lint --release=v2.15.0
```

Put detailed rule behavior and regression cases in the Go analyzer tests. Keep
the domain cases in `tools/golangci-lint-config.test.mjs` focused on plugin
activation, a representative CLI smoke test for exit status and JSON diagnostics,
and the audit's parser and report tests.

The quality integration tests run real Nx, Go, and linter commands in disposable
workspaces. They check source files on disk, per-module completion markers, lint
failure propagation, and Nx's exported task dependencies. These contracts keep
the tests independent of terminal colors and progress-message formatting. One
workspace lint-failure test exercises propagation; graphs exported from the actual
workspace commands check Go project selection, including newly added modules.
Individual failure cases use project targets or their relevant fix/check stages.
Nx caches these suites against the project definitions and configuration they read,
rather than application source changes. Fast fileset tests check selected input
inclusion and exclusion boundaries.

Run `fix:go` before staging changes across Go modules and review the diff.
It applies the shared formatters and supported linter fixes, then runs the same
lint and normal tests as `verify:go`. Use `verify:go` to format and check without
broader rewrites, or `fmt:go` to format and organize imports only. These workspace
targets select Nx projects tagged `type:go-module`. Use each project's `fmt`,
`verify`, or `fix` target to limit scope. Generated files and `testdata`
fixtures are excluded from rewrites. A fix pass can leave findings behind, so
verification still runs and fails if those findings or test failures remain.
`lint:go` remains a check without source edits for CI and other callers that need
that behavior.

The shared configuration enables Go's `modernize` suite and uses `mapcopy` to
limit `mapsloop` to copies between plain map variables. This avoids changing when
source and destination expressions are evaluated. The configuration excludes
`omitzero`, `slicessort`, `testingcontext`, and `waitgroupgo` because their edits
can change JSON output, NaN ordering, test cancellation timing, or goroutine
completion. It also excludes `slicescontains` because its edits can delete loop
comments.

`goimports` owns import layout and adds missing imports or removes unused ones;
repository imports form a local group after other dependencies. OCM imports use
the normal third-party group. We retain `gofmt` for its standard simplifications.
`gci` can remove spacing that `goimports` requires before import comments.
Both formatting and lint use `goimports` for import layout.

Both `fmt` and `lint` use `bin/tools/format-go` and the formatter policy in
[`.golangci-format.yaml`](../../.golangci-format.yaml). The command reuses
golangci-lint's exclusion and simplification code and batches eligible files
through the official `bin/tools/goimports` CLI, which shares its import resolver
across files. Both modes walk the module's source tree, including files with
build tags for other platforms or test suites. Generated files, hidden files and
directories, `vendor`, `testdata`, `node_modules`, and configured exclusions
are skipped.

The lint target runs `format-go --check` and semantic golangci-lint concurrently.
The check reports per-file diagnostics and exits nonzero on differences or tool
errors. Only the semantic linter loads packages for the active build. The tools
module pins the dependencies and compiler for both commands. CI uses the same
Nx lint target through `ocm-fleet:check`.

Nx runs `server:lint` on its own. With an empty Go build cache, the linter's
package loader and `server:test` would otherwise compile the same dependency
graph concurrently, competing for CPU during the linter's five-minute budget.
This does not limit parallelism within the linter or between the other tasks.

The VS Code adapter adds the same formatting diagnostics to its per-module
reports on save and workspace lint. It retains the previous completed report
when either tool fails and leaves it intact when the run is canceled. An
explicit alternate golangci-lint configuration uses the formatter settings in
that configuration. The editor's `--enable-only` runs use the specified semantic
checks.

Source-rewriting tasks are uncached. They finish editing before starting a fresh
Nx invocation for lint and tests, ensuring checks hash the resulting source.
The tool build and successful checks are cached against their actual inputs.

The formatter benchmark for commit `1184d99` compared the baseline and batched
implementations of `npx nx run server:lint` on identical server sources
(`70486be`) with golangci-lint 2.15.0, Go 1.26.6, and an Apple
M4 Pro with 14 logical CPUs. Each variant started with a fresh analysis cache
and a warm compiler cache. It then ran with unchanged sources and the populated
analysis cache, using `--skip-nx-cache` to run lint again.

| Cache state                            | Previous Nx run | Batched Nx run | Previous lint task | Batched lint task |
| -------------------------------------- | --------------: | -------------: | -----------------: | ----------------: |
| Fresh analysis and Nx caches           |          31.8 s |         10.2 s |            27.43 s |            5.77 s |
| Unchanged analysis inputs, Nx bypassed |           9.1 s |          6.1 s |             2.18 s |            1.81 s |
| Unchanged inputs, Nx cache hit         |          0.48 s |         0.40 s |             Cached |            Cached |

Nx run durations include tool setup and configuration verification. The staged
hook reuses the same Nx lint target and also runs workspace tests and
TypeScript checks.

Checks after a rewrite depend on Nx rehashing files from the previous scan's
modification-time window. Two invocations can see the same whole-second
timestamp even when the file contents have changed.

The common task stages live in `nx.json`'s `targetDefaults`, scoped to projects
tagged `type:go-module`. Each module opts in with empty `fmt`, `verify`, `fix`,
`fix:lint`, `check`, and `lint` target objects, overriding
cache inputs where needed and keeping its own normal test target. Nx substitutes
the project root and name; commands use `NX_WORKSPACE_ROOT` for the common
executable and config. The tag filter keeps these defaults separate from
JavaScript lint tasks.

The shared `fix:lint` definition uses golangci-lint's `--issues-exit-code=0` so
unfixable findings do not prevent the final `check` target from running lint and
tests. That check still fails on remaining findings. Keep this override on the
fix stage; putting it in `.golangci.yaml` would also silence failures from normal
lint checks. Tool failures still stop the fix stage. Shared locking and diagnostic
path settings live in `.golangci.yaml` instead of repeated command arguments.

The retained JavaScript helper manages compiler selection, staged builds, and
dependency updates, while Nx handles task orchestration. The custom executable
remains at `bin/tools/golangci-lint`, alongside `goimports` and `format-go`.

Choose an explicit stable v2 release when updating. The update task uses Go's
module tooling in a disposable copy, then publishes `go.mod` and `go.sum` for
review. Review release notes, dependency changes, and compiler compatibility;
raise the compiler pin explicitly when needed. Run the tool module, setup, and
configuration tests and lint the tooling before committing. Ordinary builds use
read-only module resolution and staged dependency files, rejecting any checksum changes.

The executables go to `bin/tools/`. Nx caches them using tool source,
module files, the build helper, and the selected compiler and host settings.
Build inputs exclude documentation, project metadata, Go tests, and test fixtures;
module tests and lint still include test code. Keep any production embedded assets
outside those excluded paths, or include them explicitly in the build inputs.
Application lint cache keys include these inputs too. Building the tool disables
CGO and ambient Go flags, experiments, and workspace overrides. During analysis,
only the compiler selection is pinned; application Go flags and CGO settings
remain in effect.

The custom version includes the executable's SHA-256 hash, which also identifies
golangci-lint's analysis cache. Changes to our analyzers, dependencies, or compiler
therefore invalidate native cached findings as well as Nx results.

To add an analyzer, implement a standard `go/analysis.Analyzer` and cover accepted
and rejected examples with `analysistest`. Register it with `register.Plugin` from
`github.com/golangci/plugin-module-register/register` in an adapter package,
blank-import that package from `main.go`, and enable the module plugin in
`.golangci.yaml`. Run the tool module, setup, configuration, and workflow tests.

CI runs the read-only checks and tests the tool and its configuration. CodeQL
builds the tool module alongside application modules, excluding test fixtures
from standalone builds.
