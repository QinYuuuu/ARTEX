package traffic

import (
	"context"
	"log"
	"time"

	trafficfile "github.com/Autumn-27/artex/builder/store/file/traffic"
)

const (
	// reclaimMaxSteps backstops the loop. Both merging and incremental_vacuum are
	// documented to stop making progress eventually, but a reclamation that cannot
	// converge must give up rather than spin holding the write lock.
	reclaimMaxSteps = 512
	// reclaimBudget caps one background reclamation. Deleting a busy host can free
	// gigabytes, and the next deletion resumes wherever this one stopped.
	reclaimBudget = 5 * time.Minute
)

// Unlink large legacy trees outside the writer lock. Shutdown waits for this work.
func (t *recorder) reapStage(stage trafficfile.DeleteStage) {
	if stage == nil {
		return
	}
	t.reaping.Go(func() {
		if err := stage.Commit(); err != nil {
			log.Printf("[traffic] 清理历史流量目录失败：%v", err)
		}
	})
}

// reclaim hands space freed by a deletion back to the filesystem. Deleting rows
// only makes them invisible: SQLite chains their pages onto a freelist, and
// deleting from the contentless_delete full-text index writes tombstones rather
// than removing the postings they hide. Neither shrinks a single byte on disk,
// and since bodies below maxInlineBody live in that same file, an install that
// captures heavily ends up holding far more than the traffic it still has.
//
// The work is done in the background, in bounded steps that drop the write lock
// between them, because it is proportional to what was deleted — freeing several
// gigabytes under one lock would stall record(), which the proxy calls before
// it replies to the client, and so would stall the requests being recorded.
// Safe to call with wmu held: the background pass simply waits for it.
//
// Best-effort throughout. Failing to reclaim costs disk space, never
// correctness, so errors are logged and the next deletion resumes the work.
func (t *recorder) reclaim() {
	if !t.reclaiming.CompareAndSwap(false, true) {
		return // one pass at a time; a second would only contend for the lock
	}
	t.reaping.Go(func() {
		defer t.reclaiming.Store(false)
		// One pinned connection for the whole pass: a long reclamation issues
		// hundreds of statements, and letting the pool hand each one a different
		// connection would both churn connections and split the freelist readings
		// that decide when to stop away from the vacuum they measure.
		ctx := context.Background()
		pass, err := t.db.BeginReclamation(ctx)
		if err != nil {
			log.Printf("[traffic] 回收索引空间失败（获取连接）：%v", err)
			return
		}
		defer pass.Close()
		deadline := time.Now().Add(reclaimBudget)
		for step := 0; ; step++ {
			t.wmu.Lock()
			progressed, err := pass.Step(ctx)
			t.wmu.Unlock()
			if err != nil {
				log.Printf("[traffic] 回收索引空间失败：%v", err)
				return
			}
			if !progressed {
				break
			}
			if t.stopping() {
				return // shutdown must not wait out the remaining budget
			}
			if step+1 >= reclaimMaxSteps {
				log.Printf("[traffic] 索引空间回收未做完（已用满 %d 步上限），下次删除时继续", reclaimMaxSteps)
				return
			}
			if time.Now().After(deadline) {
				log.Printf("[traffic] 索引空间回收未做完（已用满 %s 预算），下次删除时继续", reclaimBudget)
				return
			}
		}
		// Truncating the log is what makes the reclamation visible on disk: in WAL
		// mode the freed pages are recorded there first, and a PASSIVE checkpoint
		// would leave the log itself sitting at its high-water mark.
		t.wmu.Lock()
		defer t.wmu.Unlock()
		if err := pass.Checkpoint(ctx); err != nil {
			log.Printf("[traffic] 截断 WAL 失败：%v", err)
		}
	})
}

// Hold wmu across both reference sources and the sweep so a new file cannot
// be collected before the index references it.
func (t *recorder) gcBlobs() error {
	refs, err := t.refs.Hashes()
	if err != nil {
		return err
	}
	legacy, err := t.exchanges.HasLegacy()
	if err != nil {
		return err
	}
	if legacy {
		if err := t.files.LegacyBlobRefs(refs); err != nil {
			return err
		}
	}
	return t.files.CollectBlobs(refs)
}
