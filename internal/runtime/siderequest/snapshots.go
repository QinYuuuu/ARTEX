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
	// The request contains slices and tool schemas. A caller preparing a
	// submission must not share them with the pending checkpoint.
	request, err := CloneRequest(snap.Request)
	if err != nil {
		return nil
	}
	snap.Request = request
	return &snap
}

// takePendingSnapshots transfers one batch to the flusher. The caller holds
// the command lock until all completions, preserving serialization with submissions.
func (s *State) takePendingSnapshots() map[string]dto.SideQuestionSnapshot {
	c := &s.snapshots
	c.mu.Lock()
	defer c.mu.Unlock()
	pending := c.pending
	c.pending = make(map[string]dto.SideQuestionSnapshot)
	return pending
}

// completeSnapshot retains failed writes for retry without replacing newer
// publications. retry is false after persistence or when the parent is gone.
func (s *State) completeSnapshot(snap dto.SideQuestionSnapshot, retry bool) {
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

func (s *State) hasPendingSnapshots(taskID int64) bool {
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
