# Rules for Agents

This is the monorepo for OCM Fleet, an experimental Open Cluster Management variant using a resource manager architecture. It contains the resource manager server, CLI, proto definitions, React web UI, addons, and proof-of-concept experiments.

## Nx

- Run workspace tasks (build, test, lint, proto, image, infrastructure) through the repository's Nx CLI: `npx nx`. Deployment scripts provide platform-specific checks.
- Prefer `NX_DEFAULT_OUTPUT_STYLE=summary npx nx ...` to limit output, including from nested Nx invocations. Check the exit status and summary; on failure, inspect the reported log selectively, following nested log paths as needed. Successful task output is suppressed. Use `--outputStyle=static` when inline output is needed.
- Iterate with the relevant test target. Before staging a commit, run `npx nx run <project>:fix` for each affected project. Use `npx nx run ocm-fleet:fix` for workspace changes or `npx nx run ocm-fleet:fix:go` across Go modules.
- Review the resulting diff before staging. `fix` formats, applies supported linter fixes, and runs the same checks as `verify`. Use `verify` when you want formatting and checks without broader rewrites, or `check` when source must stay untouched. Run integration and end-to-end suites explicitly when needed.
- For new projects or quality targets, follow [the Nx project setup guide](docs/nx-projects.md); `ocm-fleet:lint:nx-projects` checks participation and shared task policy.

## Understanding the domain

OCM Fleet’s resource manager owns APIs, authorization, persistence, and orchestration. Fulfillments combine manifest, placement, and rollout strategies. Addons provide domain-specific behavior; fleetlets provide shared connectivity and delivery checks. CLI and web clients share a common core and extension mechanism.

For domain linter changes and reviews, use the [domain flow analysis scope](tools/golangci-lint/README.md#domain-flow-analysis-scope). Freeze the application cases before implementation and apply the [review and stopping rule](tools/golangci-lint/README.md#what-defines-done) when classifying feedback.

Consult these for design tasks, or when a specific reference is needed for changes in that subsystem. Paths below are relative to `docs/design/`.

- `glossary.md`: Component names and architectural boundaries
- `architecture.md`: Overall system model and relationships
- `architecture/core_model.md`: Fulfillments, strategy axes, targets, single-pod invariant
- `architecture/orchestration.md`: Placement pools, execution, re-evaluation, rollout
- `architecture/target_delivery_contract.md`: Delivery reliability, generation ordering, journaling, observations
- `architecture/fleetlet_and_transport.md`: Fleetlet channels, routing, proxying, shared enforcement
- `architecture/tenancy_and_permissions.md`: Provider, tenant, workspace, permission boundaries
- `architecture/addon_integration.md`: Addon capabilities, lifecycle, strategy and extension contracts
- `architecture/resource_identity_and_api.md`: Platform identity, extension APIs, resource representations
- `architecture/resource_indexing.md`: Fleet-wide inventory and search
- `architecture/platform_hierarchy.md`: Recursive platforms, federation, provisioning, bootstrap/pivot
- `security.md`: Delivery threat model and security choices
- `authentication.md`: Live credentials, request signing, `PausedAuth`
- `architecture/provenance.md`: Attestations, provenance profiles, authenticated trust and history
- `managed_resources.md`: Consumer-facing resources and derived fulfillments
- `architecture/open_questions.md`: Unresolved design decisions

## Designing and defining APIs

- For gRPC / proto generation and linting, see docs/buf.md
- For API design conventions (AIP-aligned), see docs/api-design.md

## Cross-cutting concerns (very important)

- This is still experimental. Don't be afraid to break contracts if it would produce a more ideal design for the task at hand. We'd rather learn and experiment with a potentially better way. There's little value to backwards compatibility for compatibility's sake.
- _Please don't casually remove comments unless they are truly no longer relevant_ (e.g. a TODO that is now implemented or obsolete, or out of date explanations). Prefer updates to removal, unless behavior is obvious from the code or signature.
- Keep design documentation up to date, but focused on the design and vision. _Do not overfit design documentation to the code, specific API, or current implementation_. It is a guide for how we intend the implementation to evolve, more than it is a description of its current state. We should update them when, during the course of implementation and planning, we realize that the design and vision itself should change, or has become out of alignment with what we are building in non-temporary ways. References to code or API are far from forbidden, but just used judiciously, to tie the desired design to the prototype.
- To document the code and implementation itself, prefer readable, self-describing code. Before adding inline comments, see if the code can be made more readable such that it is unnecessary. Keep comments timeless and respectful of the code's embedded knowledge of its responsibilities. Avoid progress narrative or work chronology. Do not embed incidental knowledge of particular callers or distant subsystems. If such a comment is warranted due to some surprising interaction, note such comments explicitly, and consider it a code smell that they are necessary.
- Prefer modern standard library abstractions and utilities, or well justified inclusion of established libraries, over custom implementations
- Follow test-driven development. When at all possible, write failing tests **first**, then write the code to make the test pass.
- When providing pull-request descriptions and titles, write them for an audience looking at the complete diff for the first time. Do not assume knowledge of the work's prior iterations during development, before the PR was opened.

## Nx Projects (autogenerated)

Regenerate: `npx nx run ocm-fleet:generate-agents`.

- @ocm-fleet/kind-plugin (extensions/kind/client) - Web console plugin for creating and managing local Kind clusters.
- @ocm-fleet/kind-server (extensions/kind/server) - Placeholder for the Kind cluster provider backend extension.
- @ocm-fleet/ocm-plugin (extensions/ocm/client) - Web console plugin for connecting Open Cluster Management hubs and enrolling their clusters.
- build-utils (sdk/build-utils) - Shared build helpers for web console plugins and UI assets.
- cli (client/cli) - Fleetctl command-line interface for OCM Fleet.
- common (sdk/common) - Shared types, utilities, and hooks for the web console and its plugins.
- deploy-aio (deploy/aio) - Startup and proxy utilities for the OCM Fleet all-in-one container.
- e2e-cli (e2e/cli) - End-to-end tests for Fleetctl workflows.
- e2e-web (e2e/web) - End-to-end tests for the OCM Fleet web console.
- go-lint-tool (tools/golangci-lint) - Go lint tooling built from an isolated module, ready for custom analyzers.
- node-plugin (sdk/node-plugin) - Private Node.js Module Federation producer plugin for Rspack.
- nx-cache-proxy (sdk/nx-cache-proxy) - Nx remote cache proxy backed by MinIO.
- ocm-fleet (.) - Workspace tasks for building, packaging, and deploying OCM Fleet.
- plugins (extensions/core/client) - Core web console plugins for managing OCM Fleet resources.
- proto (proto) - OCM Fleet API protocol definitions and code generation.
- server (server) - OCM Fleet resource manager and API server. Currently contains some embedded addons, which is an artifact of prototype code, not a desired end state. See server/AGENTS.md for agent instructions.
- shell (sdk/shell) - Portable, UI-framework-neutral shell SDK scaffold.
- web (client/web) - OCM Fleet web console with navigation, authentication, and plugin hosting. See docs/ui/AGENTS.md for agent instructions.
