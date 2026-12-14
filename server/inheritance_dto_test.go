package server

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func TestFindingProvenanceInTask(t *testing.T) {
	task := taskWithLifecycleForTest(&Task{TaskInfo: dto.TaskInfo{ID: "10"}}, taskruntime.LifecycleSnapshot{SourceTaskIDs: []int64{7, 8}})

	local := int64(10)
	if source, inherited, allowed := findingProvenanceInTask(task, &local); !allowed || inherited || source != "" {
		t.Fatalf("local finding: source=%q inherited=%v allowed=%v", source, inherited, allowed)
	}
	sourceID := int64(7)
	if source, inherited, allowed := findingProvenanceInTask(task, &sourceID); !allowed || !inherited || source != "7" {
		t.Fatalf("direct source finding: source=%q inherited=%v allowed=%v", source, inherited, allowed)
	}
	unrelated := int64(6)
	if _, _, allowed := findingProvenanceInTask(task, &unrelated); allowed {
		t.Fatal("unrelated finding must not be readable through task context")
	}
	if _, _, allowed := findingProvenanceInTask(task, nil); allowed {
		t.Fatal("detached finding must not be readable through task context")
	}
}
