// Package extension is the public composition surface for out-of-tree
// extensions. An extension repository builds a bundle binary that runs the
// full resource manager with its add-ons compiled in: the bundle's main
// calls RunCLI with the extension's add-on assembly (and any helper
// commands) instead of reimplementing the server. This package re-exports
// bootstrap's composition edge and the domain, application, and Kubernetes
// indexing value types an assembly constructs, so extension code never
// imports server/internal paths.
//
// The platform repository never references an extension; a stock
// resource-manager build is unaffected by extension consumers of this
// package.
package extension

import (
	"context"
	"log/slog"

	kubernetesaddon "github.com/stolostron/ocm-fleet/server/internal/addon/kubernetes"
	"github.com/stolostron/ocm-fleet/server/internal/application"
	"github.com/stolostron/ocm-fleet/server/internal/bootstrap"
	"github.com/stolostron/ocm-fleet/server/internal/cli"
	"github.com/stolostron/ocm-fleet/server/internal/domain"
	"github.com/stolostron/ocm-fleet/server/internal/infrastructure/sqlite"
)

// Composition edge.

type (
	Option            = bootstrap.Option
	Config            = bootstrap.Config
	ConfigInput       = bootstrap.ConfigInput
	Database          = bootstrap.Database
	SQLite            = bootstrap.SQLite
	Postgres          = bootstrap.Postgres
	Server            = bootstrap.Server
	Endpoints         = bootstrap.Endpoints
	OIDCDeps          = bootstrap.OIDCDeps
	AddonDeps         = bootstrap.AddonDeps
	AddonSpec         = bootstrap.AddonSpec
	AddonAssemblyFunc = bootstrap.AddonAssemblyFunc
	HTTPMount         = bootstrap.HTTPMount
)

var (
	NewConfig                   = bootstrap.NewConfig
	WithAddonAssembly           = bootstrap.WithAddonAssembly
	WithAdditionalAddonAssembly = bootstrap.WithAdditionalAddonAssembly
	WithWorkflowRegistry        = bootstrap.WithWorkflowRegistry
	WithOIDCDeps                = bootstrap.WithOIDCDeps
)

// Start constructs the complete resource manager graph and returns the
// ready server handle. It delegates to bootstrap.Start.
func Start(ctx context.Context, cfg Config, logger *slog.Logger, opts ...Option) (*Server, error) {
	return bootstrap.Start(ctx, cfg, logger, opts...)
}

// CLIOption extends the resource-manager CLI for a bundle binary.
type CLIOption = cli.Option

var (
	WithServeOptions = cli.WithServeOptions
	WithCommands     = cli.WithCommands
)

// RunCLI runs the standard resource-manager CLI with the bundle's
// composition options; extension bundle binaries use this as main.
func RunCLI(opts ...CLIOption) error {
	return cli.New(opts...).Execute()
}

// Add-on assembly value types.

type (
	AddonID                     = domain.AddonID
	AddonDescriptor             = domain.AddonDescriptor
	Capability                  = domain.Capability
	ManagedResourceCapability   = domain.ManagedResourceCapability
	InventoryResourceCapability = domain.InventoryResourceCapability
	DeliveryCapability          = domain.DeliveryCapability
	ExtensionResourceSchema     = domain.ExtensionResourceSchema
	ManagementSchema            = domain.ManagementSchema
	InventorySchema             = domain.InventorySchema
)

type (
	ResourceType         = domain.ResourceType
	ResourceID           = domain.ResourceID
	ResourceName         = domain.ResourceName
	TargetID             = domain.TargetID
	TargetType           = domain.TargetType
	TargetState          = domain.TargetState
	TargetInfo           = domain.TargetInfo
	Store                = domain.Store
	Vault                = domain.Vault
	ManifestType         = domain.ManifestType
	SecretRef            = domain.SecretRef
	Condition            = domain.Condition
	InventoryDeltaBatch  = domain.InventoryDeltaBatch
	InventoryDeltaReport = domain.InventoryDeltaReport
	InventoryReporter    = domain.InventoryReporter
	DeliveryReporter     = domain.DeliveryReporter
	FederatedIdentity    = domain.FederatedIdentity
	SubjectClaims        = domain.SubjectClaims
)

var (
	NewTargetInfo           = domain.NewTargetInfo
	NewTargetID             = domain.NewTargetID
	NewResourceName         = domain.NewResourceName
	NewCondition            = domain.NewCondition
	TargetStateInitializing = domain.TargetStateInitializing
	TargetStateReady        = domain.TargetStateReady
	ConditionTrue           = domain.ConditionTrue
	ConditionFalse          = domain.ConditionFalse
	ErrInvalidArgument      = domain.ErrInvalidArgument
	ErrNotFound             = domain.ErrNotFound
	ErrAlreadyExists        = domain.ErrAlreadyExists
)

// Connect wiring.

type (
	ConnectInput         = application.ConnectInput
	TargetService        = application.TargetService
	AuthorizationContext = application.AuthorizationContext
)

var (
	AuthFromContext = application.AuthFromContext
	ContextWithAuth = application.ContextWithAuth
)

// NewTargetService builds the target registration service over the shared
// store. An extension uses it to register the Kubernetes targets it
// provisions.
func NewTargetService(store Store) *TargetService {
	return &application.TargetService{Store: store}
}

// Test support: real persistence for extension test harnesses, mirroring
// the platform's own application-layer tests.

type SQLiteStore = sqlite.Store

var OpenTestDB = sqlite.OpenTestDB

// Kubernetes target registration and inventory indexing for provisioned
// clusters. Present on AddonDeps.Indexing when the kubernetes add-on is
// enabled; target properties use the Prop* keys below.

type (
	IndexingRuntime   = kubernetesaddon.IndexingRuntime
	IndexConfig       = kubernetesaddon.IndexConfig
	IndexRuntimeInput = kubernetesaddon.IndexRuntimeInput
	Resource          = kubernetesaddon.Resource
)

var (
	IndexConfigFromTarget          = kubernetesaddon.IndexConfigFromTarget
	NewIndexRuntimeInput           = kubernetesaddon.NewIndexRuntimeInput
	RetryLocalEnvelope             = kubernetesaddon.RetryLocalEnvelope
	LocalEnsureRetryDeadline       = kubernetesaddon.LocalEnsureRetryDeadline
	KubernetesTargetType           = kubernetesaddon.TargetType
	KubernetesManifestManifestType = kubernetesaddon.ManifestManifestType
	PropAPIServer                  = kubernetesaddon.PropAPIServer
	PropCACert                     = kubernetesaddon.PropCACert
	PropClusterResourceName        = kubernetesaddon.PropClusterResourceName
	PropIndexAllowList             = kubernetesaddon.PropIndexAllowList
	PropServiceAccountTokenRef     = kubernetesaddon.PropServiceAccountTokenRef
)
