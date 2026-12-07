package testutil

import (
	"context"
	"sync"
)

// Gate holds an operation at a test observer callback until the test releases it.
type Gate struct {
	reached     chan struct{}
	released    chan struct{}
	reachOnce   sync.Once
	releaseOnce sync.Once
}

// NewGate returns a gate that blocks until released.
func NewGate() *Gate {
	return &Gate{reached: make(chan struct{}), released: make(chan struct{})}
}

// Block signals that the operation reached the gate and waits for release or cancellation.
func (g *Gate) Block(ctx context.Context) {
	g.reachOnce.Do(func() { close(g.reached) })
	select {
	case <-g.released:
	case <-ctx.Done():
	}
}

// Wait waits for an operation to reach the gate.
func (g *Gate) Wait(ctx context.Context) error {
	select {
	case <-g.reached:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release opens the gate for all current and future callers of Block.
func (g *Gate) Release() {
	g.releaseOnce.Do(func() { close(g.released) })
}
