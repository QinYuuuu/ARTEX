package task

import (
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestAdmissionDecisions(t *testing.T) {
	running := LifecycleSnapshot{Status: "running"}
	for _, tc := range []struct {
		name  string
		state AdmissionState
		want  AdmissionDecision
	}{
		{
			"free slot",
			AdmissionState{Lifecycle: running, Limited: true, Limit: 2, Running: 1, Ready: true},
			AdmissionDecision{Status: "running", ResumeOnFailure: true},
		},
		{
			"last slot occupied",
			AdmissionState{Lifecycle: running, Limited: true, Limit: 2, Running: 2, Ready: true},
			AdmissionDecision{Status: "running", Reason: AtCapacity, Pause: true, ResumeOnFailure: true},
		},
		{
			"backlog precedes capacity",
			AdmissionState{Lifecycle: running, Limited: true, Limit: 1, Running: 2, Ready: true, ReadyBacklog: true},
			AdmissionDecision{Status: "running", Reason: ReadyBacklog, Pause: true, ResumeOnFailure: true},
		},
		{
			"missing model precedes backlog",
			AdmissionState{Lifecycle: running, Limited: true, Limit: 1, Started: true, ReadyBacklog: true},
			AdmissionDecision{Status: "running", Reason: ModelUnavailable, Pause: true, ResumeOnFailure: true},
		},
		{
			"running task keeps its slot when limit falls",
			AdmissionState{Lifecycle: running, Limited: true, Limit: 1, Running: 2, Started: true, Ready: true, ReadyBacklog: true},
			AdmissionDecision{Status: "running"},
		},
		{
			"unlimited does not wait for a model",
			AdmissionState{Lifecycle: running, ReadyBacklog: true},
			AdmissionDecision{Status: "running", ResumeOnFailure: true},
		},
		{
			"revival changes terminal status",
			AdmissionState{Lifecycle: LifecycleSnapshot{Status: "timeout"}, Started: true},
			AdmissionDecision{Status: "running", Pause: true, ResumeOnFailure: true},
		},
		{
			"existing engine barrier survives failure",
			AdmissionState{Lifecycle: running, Started: true, EnginePaused: true},
			AdmissionDecision{Status: "running", Pause: true},
		},
		{
			"queued loops require admission",
			AdmissionState{Lifecycle: LifecycleSnapshot{Status: "running", Queued: true}, Started: true, Limited: true, Ready: true, Limit: 1, Running: 1},
			AdmissionDecision{Status: "running", Reason: AtCapacity, Pause: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.state.Decide())
		})
	}
}

func TestPromotionCandidatesUseNanosecondsAndLegacyCreationTime(t *testing.T) {
	at := int64(30 * time.Second)
	queued := func(id string, stamp int64) Handle {
		return NewHandle(dto.TaskInfo{ID: id, CreatedAt: 30}, LifecycleSnapshot{Queued: true, QueuedAt: stamp}, LLMState{}, nil)
	}
	first, second := queued("20", at-1), queued("2", 0)
	third, last := queued("10", at), queued("1", at+1)
	var registry taskRegistry
	registry.Write(func(w Writer) {
		for _, h := range []Handle{last, third, second, first} {
			w.Put(h)
		}
		w.Put(NewHandle(dto.TaskInfo{ID: "3"}, LifecycleSnapshot{}, LLMState{}, nil))
		w.Put(NewHandle(dto.TaskInfo{ID: "4"}, LifecycleSnapshot{Queued: true, Paused: true}, LLMState{}, nil))
		w.Put(NewHandle(dto.TaskInfo{ID: "5"}, LifecycleSnapshot{Queued: true, Status: "done"}, LLMState{}, nil))
	})
	require.Equal(t, []Handle{first, second, third, last}, registry.PromotionCandidates())
}
