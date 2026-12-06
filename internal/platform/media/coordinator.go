// Package media coordinates changes to files under data/media with whole-instance
// backups. Base keeps media files immutable: a replacement writes a new file,
// updates the database reference, then deletes the old file. Writers must hold
// Mutate across that whole sequence; backups hold Snapshot while taking the
// database snapshot and staging the media tree.
package media

import "sync"

// Coordinator is a process-wide read/write lock for media mutations and backup
// snapshots. Multiple backups may snapshot concurrently; a media mutation is
// exclusive. The zero value is not usable; call NewCoordinator once in app and
// inject that same pointer into every module that writes data/media. Business
// modules must never create a private Coordinator, or their writes will race a
// backup snapshot.
type Coordinator struct {
	mu sync.RWMutex
}

// NewCoordinator creates a coordinator shared by every module that writes or
// backs up data/media.
func NewCoordinator() *Coordinator { return &Coordinator{} }

// Mutate runs fn with exclusive access. It must cover writing the new file,
// updating the database reference and deleting the old file, in that order.
func (c *Coordinator) Mutate(fn func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return fn()
}

// Snapshot runs fn with shared access. It must cover the database snapshot and
// staging of media files; the staged files are then independent of later
// deletions. Media writers must not modify a file in place.
func (c *Coordinator) Snapshot(fn func() error) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return fn()
}
