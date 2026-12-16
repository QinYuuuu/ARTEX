package task

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
)

// admissionState captures one request under the registry's admission lock.
type admissionState struct {
	Lifecycle    LifecycleSnapshot
	EnginePaused bool
	Started      bool
	Ready        bool
	Limited      bool
	Limit        int
	Running      int
	ReadyBacklog bool
}

type queueReason uint8

const (
	admitNow queueReason = iota
	modelUnavailable
	readyBacklog
	atCapacity
)

type admissionDecision struct {
	Status          string
	Reason          queueReason
	Pause           bool
	ResumeOnFailure bool
}

// CanWake avoids scanning the queue for work added to an admitted task.
// Lowering the limit must not park its already-running loops.
func (a admissionState) CanWake() bool {
	l := a.Lifecycle
	return a.Started && !l.Paused && !a.EnginePaused && !l.Queued &&
		!dto.IsTaskTerminal(l.Status) && (!a.Limited || a.Ready)
}

// Decide computes the transition without touching the engine or persistence.
// A wake-up still requires a compare-and-commit against the observed status.
func (a admissionState) Decide() admissionDecision {
	l := a.Lifecycle
	d := admissionDecision{Status: l.Status}
	if a.CanWake() {
		return d
	}
	if a.Limited {
		switch {
		case !a.Ready:
			d.Reason = modelUnavailable
		case a.ReadyBacklog:
			d.Reason = readyBacklog
		case a.Running >= a.Limit:
			d.Reason = atCapacity
		}
	}
	terminal := dto.IsTaskTerminal(l.Status)
	if terminal {
		d.Status = "running"
	}
	held := l.Paused || a.EnginePaused || l.Queued
	d.Pause = held || terminal || d.Reason != admitNow
	d.ResumeOnFailure = !held
	return d
}

// eligibleForPromotion must be checked again on a fresh snapshot before
// committing. A deadline can expire while the scheduler processes the queue.
func eligibleForPromotion(l LifecycleSnapshot) bool {
	return l.Queued && !l.Paused && !dto.IsTaskTerminal(l.Status)
}

// PromotionCandidates sorts detached keys so concurrent status changes cannot
// change the comparison during the sort. Older rows have only creation seconds.
func (r *taskRegistry) PromotionCandidates() []Handle {
	// Capture membership under the registry lock and release it before
	// reading individual lifecycles. Display order and pinning are irrelevant.
	var tasks []Handle
	r.read(func(v registryView) { tasks = v.List() })
	type entry struct {
		task Handle
		id   string
		at   int64
	}
	var queue []entry
	for _, task := range tasks {
		l := task.SnapshotLifecycle()
		if !eligibleForPromotion(l) {
			continue
		}
		at := l.QueuedAt
		if at == 0 {
			at = task.Info().CreatedAt * int64(time.Second)
		}
		queue = append(queue, entry{task: task, id: task.TaskID(), at: at})
	}
	slices.SortStableFunc(queue, func(a, b entry) int {
		if a.at != b.at {
			return cmp.Compare(a.at, b.at)
		}
		// Numeric task IDs are monotonic, including within the same second.
		x, xErr := strconv.ParseInt(a.id, 10, 64)
		y, yErr := strconv.ParseInt(b.id, 10, 64)
		if xErr == nil && yErr == nil {
			return cmp.Compare(x, y)
		}
		return cmp.Compare(a.id, b.id)
	})
	for i, item := range queue {
		tasks[i] = item.task
	}
	return tasks[:len(queue)]
}
