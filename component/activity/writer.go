package activity

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

type writer struct {
	events       db.ExplorationActivityStore
	explorations db.ExplorationStore
}

func NewWriter() component.ActivityWriter {
	return &writer{
		events:       db.NewExplorationActivityStore(),
		explorations: db.NewExplorationStore(),
	}
}

// Append retries the same event before diagnosing a dropped write. Publication
// and the per-task drop count belong to the live engine.
func (w *writer) Append(info dto.TaskInfo, event dto.ActivityEvent) (int64, error) {
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		var id int64
		id, err = w.events.AppendActivity(info.ExplorationID, db.Activity(event))
		if err == nil {
			if attempt > 1 {
				log.Printf("[activity] task %s 写入第 %d 次重试成功 (worker=%s kind=%s tool=%s)",
					info.ID, attempt, event.Worker, event.Kind, event.Tool)
			}
			return id, nil
		}
		log.Printf("[activity] task %s 写入失败 (第 %d/3 次, worker=%s kind=%s tool=%s expID=%d): %v",
			info.ID, attempt, event.Worker, event.Kind, event.Tool, info.ExplorationID, err)
		time.Sleep(time.Duration(attempt) * 25 * time.Millisecond)
	}

	reason, probeParent := db.ActivityWriteFailure(err)
	diag := ""
	if probeParent && w.explorations != nil {
		expID := info.ExplorationID
		if exists, refs, maxID, dErr := w.explorations.ExplorationDiag(expID); dErr != nil {
			diag = fmt.Sprintf(" | FK诊断查询失败(task.ExplorationID=%d): %v", expID, dErr)
		} else {
			diag = fmt.Sprintf(" | FK诊断: task.ExplorationID=%d exploration存在=%v 引用它的task数=%d MAX(exploration.id)=%d",
				expID, exists, refs, maxID)
		}
	}
	return 0, fmt.Errorf("reason=%s summary=%q: %w%s", reason, preview(event.Summary, 80), err, diag)
}

func preview(s string, n int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
