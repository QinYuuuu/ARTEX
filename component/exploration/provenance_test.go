package exploration

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
)

func TestFindingProvenanceInTask(t *testing.T) {
	task := dto.ExplorationTask{ID: "10", SourceTaskIDs: []int64{7, 8}}

	local := int64(10)
	if source, inherited, allowed := FindingProvenance(task, &local); !allowed || inherited || source != "" {
		t.Fatalf("local finding: source=%q inherited=%v allowed=%v", source, inherited, allowed)
	}
	sourceID := int64(7)
	if source, inherited, allowed := FindingProvenance(task, &sourceID); !allowed || !inherited || source != "7" {
		t.Fatalf("direct source finding: source=%q inherited=%v allowed=%v", source, inherited, allowed)
	}
	unrelated := int64(6)
	if _, _, allowed := FindingProvenance(task, &unrelated); allowed {
		t.Fatal("unrelated finding must not be readable through task context")
	}
	if _, _, allowed := FindingProvenance(task, nil); allowed {
		t.Fatal("detached finding must not be readable through task context")
	}
}
