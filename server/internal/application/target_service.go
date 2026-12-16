package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// TargetService manages target registration and queries.
type TargetService struct {
	Store domain.Store
}

// Register creates a target and a corresponding inventory item
// atomically within a single transaction. Delegates to
// [domain.TargetRegistrar] for the core registration logic.
func (s *TargetService) Register(ctx context.Context, target domain.TargetInfo) error {
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.RollbackOnExit()

	reg := &domain.TargetRegistrar{
		Targets:   tx.Targets(),
		Inventory: tx.Inventory(),
	}
	if err := reg.Register(ctx, target); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkReady transitions an initializing target to ready, preserving its
// registered metadata. It is idempotent for targets that are already ready.
func (s *TargetService) MarkReady(ctx context.Context, id domain.TargetID) error {
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.RollbackOnExit()

	target, err := tx.Targets().Get(ctx, id)
	if err != nil {
		return fmt.Errorf("get target %q before marking Ready: %w", id, err)
	}
	if target.State() == domain.TargetStateReady {
		return tx.Commit()
	}
	if target.State() != domain.TargetStateInitializing {
		return fmt.Errorf("%w: target %q cannot transition from %q to Ready",
			domain.ErrInvalidArgument, id, target.State())
	}
	ready := domain.NewTargetInfo(
		target.ID(),
		target.Type(),
		target.Name(),
		domain.TargetStateReady,
		target.Labels(),
		target.Properties(),
		target.AcceptedManifestTypes(),
	)
	if err := tx.Targets().CreateOrUpdate(ctx, ready); err != nil {
		return fmt.Errorf("mark target %q Ready: %w", id, err)
	}
	return tx.Commit()
}

// Get retrieves a target by ID.
func (s *TargetService) Get(ctx context.Context, id domain.TargetID) (domain.TargetInfo, error) {
	tx, err := s.Store.BeginReadOnly(ctx)
	if err != nil {
		return domain.TargetInfo{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.RollbackOnExit()

	t, err := tx.Targets().Get(ctx, id)
	if err != nil {
		return domain.TargetInfo{}, err
	}
	return t, tx.Commit()
}

// RegisterOrVerify atomically registers a target and its registrar-
// derived inventory item. If the target already exists, it verifies
// that the existing target's semantic fields match the new one and that
// the corresponding "target:<id>" inventory item also exists. Returns
// true when a new target was created, false when an existing target was
// verified as matching. Returns an error when:
//   - the existing target's fields drift from the new declaration,
//   - either the target or its inventory item is missing (broken pair),
//   - or an unexpected I/O error occurs.
func (s *TargetService) RegisterOrVerify(ctx context.Context, target domain.TargetInfo) (created bool, err error) {
	registerErr := s.Register(ctx, target)
	if registerErr == nil {
		return true, nil
	}
	if !errors.Is(registerErr, domain.ErrAlreadyExists) {
		return false, registerErr
	}

	// Normalize the expected target so InventoryItemID is derived.
	expected := domain.NewTargetInfo(
		target.ID(), target.Type(), target.Name(), target.State(),
		target.Labels(), target.Properties(), target.AcceptedManifestTypes(),
	)

	tx, err := s.Store.BeginReadOnly(ctx)
	if err != nil {
		return false, fmt.Errorf("begin read tx for target verification: %w", err)
	}
	defer tx.RollbackOnExit()

	existing, targetErr := tx.Targets().Get(ctx, target.ID())
	if targetErr != nil {
		if errors.Is(targetErr, domain.ErrNotFound) {
			return false, fmt.Errorf(
				"%w: target %q: registrar-derived inventory item exists but target row is missing",
				domain.ErrInvalidArgument, target.ID(),
			)
		}
		return false, fmt.Errorf("get existing target for verification: %w", targetErr)
	}

	_, invErr := tx.Inventory().Get(ctx, expected.InventoryItemID())
	if invErr != nil {
		if errors.Is(invErr, domain.ErrNotFound) {
			return false, fmt.Errorf(
				"%w: target %q: target row exists but registrar-derived inventory item %q is missing",
				domain.ErrInvalidArgument, target.ID(), expected.InventoryItemID(),
			)
		}
		return false, fmt.Errorf("get inventory item for target verification: %w", invErr)
	}

	if err := domain.VerifyTargetMatch(expected, existing); err != nil {
		return false, err
	}
	return false, tx.Commit()
}

// RegisterOrUpdate atomically registers a target and its registrar-
// derived inventory item, or reconciles an existing target's declaration
// in place. Identity fields (type and name) must match the existing
// target; drifted state, labels, properties, or accepted manifest types
// replace the stored declaration so a reconnecting registrar can evolve
// its target — for example, widening an inventory allow-list — without
// reprovisioning. An existing Ready target never regresses to
// Initializing, because a redeclaration carries the registrar's intent,
// not an observed lifecycle transition. Returns true when a new target
// was created, false when an existing target was reconciled. Returns an
// error when:
//   - the existing target's type or name drift from the new declaration,
//   - either the target or its inventory item is missing (broken pair),
//   - or an unexpected I/O error occurs.
func (s *TargetService) RegisterOrUpdate(ctx context.Context, target domain.TargetInfo) (created bool, err error) {
	registerErr := s.Register(ctx, target)
	if registerErr == nil {
		return true, nil
	}
	if !errors.Is(registerErr, domain.ErrAlreadyExists) {
		return false, registerErr
	}

	// Normalize the declaration so InventoryItemID is derived.
	updated := domain.NewTargetInfo(
		target.ID(), target.Type(), target.Name(), target.State(),
		target.Labels(), target.Properties(), target.AcceptedManifestTypes(),
	)

	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin tx for target reconcile: %w", err)
	}
	defer tx.RollbackOnExit()

	existing, targetErr := tx.Targets().Get(ctx, target.ID())
	if targetErr != nil {
		if errors.Is(targetErr, domain.ErrNotFound) {
			return false, fmt.Errorf(
				"%w: target %q: registrar-derived inventory item exists but target row is missing",
				domain.ErrInvalidArgument, target.ID(),
			)
		}
		return false, fmt.Errorf("get existing target for reconcile: %w", targetErr)
	}
	if existing.Type() != updated.Type() {
		return false, fmt.Errorf(
			"%w: target %q type drift: existing %q, new %q",
			domain.ErrInvalidArgument, updated.ID(), existing.Type(), updated.Type(),
		)
	}
	if existing.Name() != updated.Name() {
		return false, fmt.Errorf(
			"%w: target %q name collision: existing %q, new %q",
			domain.ErrInvalidArgument, updated.ID(), existing.Name(), updated.Name(),
		)
	}
	if existing.State() == domain.TargetStateReady {
		updated = domain.NewTargetInfo(
			updated.ID(), updated.Type(), updated.Name(), domain.TargetStateReady,
			updated.Labels(), updated.Properties(), updated.AcceptedManifestTypes(),
		)
	}

	if _, invErr := tx.Inventory().Get(ctx, updated.InventoryItemID()); invErr != nil {
		if errors.Is(invErr, domain.ErrNotFound) {
			return false, fmt.Errorf(
				"%w: target %q: target row exists but registrar-derived inventory item %q is missing",
				domain.ErrInvalidArgument, updated.ID(), updated.InventoryItemID(),
			)
		}
		return false, fmt.Errorf("get inventory item for target reconcile: %w", invErr)
	}

	if err := tx.Targets().CreateOrUpdate(ctx, updated); err != nil {
		return false, fmt.Errorf("reconcile target %q: %w", updated.ID(), err)
	}
	props, _ := json.Marshal(updated.Properties())
	if err := tx.Inventory().CreateOrUpdate(ctx, domain.NewInventoryItem(
		updated.InventoryItemID(),
		domain.InventoryItemType(updated.Type()),
		updated.Name(),
		props,
		updated.Labels(),
		nil,
		time.Now().UTC(),
	)); err != nil {
		return false, fmt.Errorf("reconcile inventory item for target %q: %w", updated.ID(), err)
	}
	return false, tx.Commit()
}

// Deregister removes a target and its registrar-derived inventory item.
func (s *TargetService) Deregister(ctx context.Context, id domain.TargetID) error {
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.RollbackOnExit()

	if err := tx.Targets().Delete(ctx, id); err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("delete target %q: %w", id, err)
		}
	}
	invID := domain.InventoryItemID("target:" + string(id))
	if err := tx.Inventory().Delete(ctx, invID); err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("delete inventory item %q: %w", invID, err)
		}
	}
	return tx.Commit()
}

// List returns all registered targets.
func (s *TargetService) List(ctx context.Context) ([]domain.TargetInfo, error) {
	tx, err := s.Store.BeginReadOnly(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.RollbackOnExit()

	targets, err := tx.Targets().List(ctx)
	if err != nil {
		return nil, err
	}
	return targets, tx.Commit()
}
