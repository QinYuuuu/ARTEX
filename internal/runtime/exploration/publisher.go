package exploration

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// Publisher owns the live stream and heartbeat for all producers in one runtime.
type Publisher struct {
	Broadcaster
	Activities   db.ExplorationActivityStore
	Explorations db.ExplorationStore
	lastAct      sync.Map // task ID -> Unix seconds
	dropCnt      sync.Map // task ID -> *atomic.Int64
}

func (p *Publisher) Touch(id string) { p.lastAct.Store(id, time.Now().Unix()) }

func (p *Publisher) LastActivity(id string) int64 {
	v, _ := p.lastAct.Load(id)
	ts, _ := v.(int64)
	return ts
}

// Forget runs after all task producers have exited.
func (p *Publisher) Forget(id string) {
	p.lastAct.Delete(id)
	p.dropCnt.Delete(id)
}

// Agent callbacks and live subscribers still use the original activity type.
// Keep both conversions lossless, including timestamps and optional token counts.
func (p *Publisher) AgentEmitter(info dto.TaskInfo) func(db.Activity) {
	return func(record db.Activity) { p.Emit(info, dto.ActivityEvent(record)) }
}

// Emit publishes only committed events. A dropped write still counts
// as activity for the task heartbeat.
func (p *Publisher) Emit(t dto.TaskInfo, event dto.ActivityEvent) dto.ActivityEvent {
	id, err := p.appendActivity(t, event)
	if err != nil {
		v, _ := p.dropCnt.LoadOrStore(t.ID, new(atomic.Int64))
		n := v.(*atomic.Int64).Add(1)
		log.Printf("[activity] task %s 丢弃活动记录(该任务累计第 %d 条) worker=%s kind=%s tool=%s tuid=%s %v",
			t.ID, n, event.Worker, event.Kind, event.Tool, event.ToolUseID, err)
		p.Touch(t.ID)
		return event
	}
	event.ID = id
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now()
	}
	p.Publish(t.ID, db.Activity(event))
	p.Touch(t.ID)
	return event
}
