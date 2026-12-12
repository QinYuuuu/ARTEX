package siderequest

import (
	"sync"

	"github.com/Autumn-27/artex/common/dto"
)

// snapshotState owns the cache and its lock separately from run admission.
// Published snapshots are immutable, matching the publisher's existing contract.
type snapshotState struct {
	mu      sync.Mutex
	pending map[string]dto.SideQuestionSnapshot
	latest  map[string]dto.SideQuestionSnapshot
	seen    map[string][2]int64
}

func (s *State) PublishSnapshot(snap dto.SideQuestionSnapshot) {
	c := &s.snapshots
	c.mu.Lock()
	defer c.mu.Unlock()
	key := snap.Parent.Key()
	old, ok := c.seen[key]
	if ok && (old[0] > snap.RunID || old[0] == snap.RunID && old[1] >= snap.Version) {
		return
	}
	if c.seen == nil {
		c.seen = make(map[string][2]int64)
		c.latest = make(map[string]dto.SideQuestionSnapshot)
	}
	if c.pending == nil {
		c.pending = make(map[string]dto.SideQuestionSnapshot)
	}
	c.latest[key] = snap
	c.seen[key] = [2]int64{snap.RunID, snap.Version}
	c.pending[key] = snap
}

func (s *State) LatestSnapshot(parent dto.SideQuestionParent) *dto.SideQuestionSnapshot {
	c := &s.snapshots
	c.mu.Lock()
	snap, ok := c.latest[parent.Key()]
	c.mu.Unlock()
	if !ok {
		return nil
	}
	return &snap
}

// TakePendingSnapshots transfers one batch to the flusher. The caller holds
// LockCommands until all completions, preserving serialization with submissions.
func (s *State) TakePendingSnapshots() map[string]dto.SideQuestionSnapshot {
	c := &s.snapshots
	c.mu.Lock()
	defer c.mu.Unlock()
	pending := c.pending
	c.pending = make(map[string]dto.SideQuestionSnapshot)
	return pending
}

// CompleteSnapshot retains failed writes for retry without replacing newer
// publications. retry is false after persistence or when the parent is gone.
func (s *State) CompleteSnapshot(snap dto.SideQuestionSnapshot, retry bool) {
	c := &s.snapshots
	c.mu.Lock()
	defer c.mu.Unlock()
	key := snap.Parent.Key()
	if !retry {
		if cur, ok := c.latest[key]; ok && cur.RunID == snap.RunID && cur.Version == snap.Version {
			delete(c.latest, key)
		}
	} else if newer, ok := c.pending[key]; !ok || newer.RunID < snap.RunID || newer.RunID == snap.RunID && newer.Version < snap.Version {
		if c.pending == nil {
			c.pending = make(map[string]dto.SideQuestionSnapshot)
		}
		c.pending[key] = snap
	}
}

func (s *State) HasPendingSnapshots(taskID int64) bool {
	c := &s.snapshots
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, snap := range c.pending {
		if snap.Parent.TaskID == taskID {
			return true
		}
	}
	return false
}
