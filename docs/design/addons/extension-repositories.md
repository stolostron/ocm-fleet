# Out-of-Tree Extension Repositories

**Status:** Proof of concept. One extension — OpenShift on AWS
(`ocm-fleet-extension-openshift-aws`) — exercises the model end to end.
The remote addon Connect model remains the intended production end state
for full process and trust isolation; this document describes the
build-time bundling bridge that lets an extension ship independently today.

## Model

An extension lives in its own repository and ships three artifacts:

1. **Server extension** — Go packages that compile against the platform's
   public extension contract and are linked into a _bundle binary_: a
   resource-manager executable whose composition substitutes the
   extension's add-on assembly for the production one.
2. **UI plugin** — a Scalprum plugin package whose built dist merges into
   the web assets at bundle-build time.
3. **Deployment profiles** — packaging for the two supported hosting
   shapes: a single-pod all-in-one bundle for demo and first-touch use,
   and production-shaped hosting where installer execution runs in
   per-operation worker pods.

The platform repository never references an extension. Stock
resource-manager and web builds produce identical artifacts whether or not
any extension exists on the machine.

## Composition contract

Bootstrap remains the sole composition edge. The public `server/extension`
package is its outward face: it re-exports the composition options and the
domain, application, and Kubernetes-indexing value types an assembly
constructs, so extension code never imports `server/internal` paths.

- **Add-on assembly** (`WithAddonAssembly`, `WithAdditionalAddonAssembly`)
  contributes descriptors, schemas, targets, and lifecycle hooks through
  the standard Enable/Connect manager — the same lifecycle in-tree
  addons use. The substitution form replaces the production assembly
  (tests and custom compositions); bundle binaries append their
  extension's spec on top of it.
- **HTTP mounts** (`AddonSpec.HTTPMounts`) contribute authenticated route
  prefixes. Bootstrap wraps them with the same authn middleware as core
  routes, so an extension API inherits platform authentication and
  authorization context unchanged.
- **CLI options** (`WithServeOptions`, `WithCommands`) keep the full
  resource-manager CLI in the bundle binary and let the extension add
  helper commands its child processes invoke.

Compatibility is a build-time property of the bundle: the extension
repository pins a platform commit as a Go module requirement, and the
bundle image assembles from that pinned platform plus the extension.
There is no runtime loading of extension code.

## UI distribution

FleetPlugin stamps registry identity (name, key, label) into every plugin
manifest it builds, so a plugin dist is self-describing. Bundle builds
pass extra plugin dist directories through `OCM_FLEET_EXTRA_PLUGIN_DISTS`;
the merge and registry tools skip missing directories, so stock builds are
unchanged. The intended end state is OCI artifact distribution with
runtime registration (see
[addon-ui-architecture.md](../addon-ui-architecture.md)); build-time
merging is the POC bridge.

## Deployment profiles

- **Single pod (demo):** the bundle binary replaces the resource-manager
  binary inside the all-in-one image, and the web image merges the
  extension plugin dist. Both reuse the platform packaging as build
  inputs, so the extension repository owns no forked packaging of its own.
- **Production shape:** installer commands execute in per-operation worker
  pods through a pluggable execution backend in the provisioner. The
  journaling, credential isolation, and provenance-checked cleanup
  semantics are identical to in-process execution; only the execution
  target changes.

## Working example

The OpenShift-on-AWS extension
([jnpacker/ocm-fleet-extension-openshift-aws](https://github.com/jnpacker/ocm-fleet-extension-openshift-aws))
exercises this model end to end. Its
[assembly guide](https://github.com/jnpacker/ocm-fleet-extension-openshift-aws/blob/main/docs/ASSEMBLY.md)
documents exactly how the two repositories connect, how the single-unit
demo bundle is assembled, and what a multi-pod deployment still needs.

## Known gaps

- The in-process Go contract is deeper than the addon descriptor alone:
  target registration, inventory reporting, and Kubernetes indexing
  integration pull a meaningful slice of the application and addon
  surfaces into the public package. Remote Connect keeps the boundary
  narrow where bundling cannot.
- The shared Clusters list renders any `*/Cluster` resource type
  generically, but provider-owned row actions and service labels have no
  extension point yet; extensions own their detail pages and lifecycle
  actions for now.
- Operations that have not yet registered a target are visible only
  through the extension's own UI. Surfacing pending operations in the
  shared list needs an inventory or feed extension point.
