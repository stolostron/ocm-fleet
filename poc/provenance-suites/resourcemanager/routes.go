package resourcemanager

import (
	"errors"
	"fmt"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

// RegisterDeliveryAgent installs one verifier route serving several targets.
// Its caches are shared by those targets. An already-running verifier corrects
// stale sender knowledge through delivery feedback, never an assembly-time RPC.
// Acceptance may enqueue target work before its route exists. Each new route
// starts with empty acknowledged checkpoints and learns progress from responses.
func (m *Manager) RegisterDeliveryAgent(id protocol.AgentID, targets []protocol.TargetID, agent DeliveryAgent) error {
	if id == "" || len(id) > 256 || len(targets) == 0 || agent == nil {
		return errors.New("agent ID, targets, and delivery transport are required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.routes[id]; exists {
		return fmt.Errorf("delivery agent %q is already registered", id)
	}
	seen := make(map[protocol.TargetID]struct{}, len(targets))
	for _, target := range targets {
		if target == "" || len(target) > 4096 {
			return errors.New("invalid target ID")
		}
		if _, duplicate := seen[target]; duplicate {
			return errors.New("duplicate target in agent registration")
		}
		seen[target] = struct{}{}
		if _, exists := m.agents[string(target)]; exists {
			return fmt.Errorf("delivery agent for target %q is already registered", target)
		}
	}
	route := &agentRoute{id: id, agent: agent, checkpoints: make(map[protocol.LogDomainID]protocol.Checkpoint)}
	m.routes[id] = route
	for _, target := range targets {
		m.agents[string(target)] = route
	}
	return nil
}
