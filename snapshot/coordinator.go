package snapshot

import "sync"

type Coordinator struct {
	mu sync.RWMutex
}

func NewCoordinator() *Coordinator {
	return &Coordinator{}
}

// BeginWrite blocks while a snapshot is being created.
func (c *Coordinator) BeginWrite() {
	c.mu.RLock()
}

// EndWrite releases the write lock.
func (c *Coordinator) EndWrite() {
	c.mu.RUnlock()
}

// BeginSnapshot blocks until all active writes have finished,
// then prevents new writes from starting.
func (c *Coordinator) BeginSnapshot() {
	c.mu.Lock()
}

// EndSnapshot allows writes to continue.
func (c *Coordinator) EndSnapshot() {
	c.mu.Unlock()
}
