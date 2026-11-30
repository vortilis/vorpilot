// dispatch_generation.go fences resource callbacks from retired informer generations.
package informer

import "sync"

// dispatchGeneration keeps a stopped reflector's late callbacks from reaching
// holders after a replacement starts, without waiting for a stalled Watch RPC.
type dispatchGeneration struct {
	mu      sync.Mutex
	retired bool
	active  int
	drained chan struct{}
}

func newDispatchGeneration() *dispatchGeneration {
	return &dispatchGeneration{drained: make(chan struct{})}
}

func (g *dispatchGeneration) enter() bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	if g.retired {
		g.mu.Unlock()
		return false
	}
	g.active++
	g.mu.Unlock()
	return true
}

func (g *dispatchGeneration) leave() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.active--
	if g.retired && g.active == 0 {
		close(g.drained)
	}
	g.mu.Unlock()
}

func (g *dispatchGeneration) retire() <-chan struct{} {
	if g == nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	g.mu.Lock()
	if !g.retired {
		g.retired = true
		if g.active == 0 {
			close(g.drained)
		}
	}
	g.mu.Unlock()
	return g.drained
}
