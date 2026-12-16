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
		state admissionState
		want  admissionDecision
	}{
		{
			"free slot",
			admissionState{Lifecycle: running, Limited: true, Limit: 2, Running: 1, Ready: true},
			admissionDecision{Status: "running", ResumeOnFailure: true},
		},
		{
			"last slot occupied",
			admissionState{Lifecycle: running, Limited: true, Limit: 2, Running: 2, Ready: true},
			admissionDecision{Status: "running", Reason: atCapacity, Pause: true, ResumeOnFailure: true},
		},
		{
			"backlog precedes capacity",
			admissionState{Lifecycle: running, Limited: true, Limit: 1, Running: 2, Ready: true, ReadyBacklog: true},
			admissionDecision{Status: "running", Reason: readyBacklog, Pause: true, ResumeOnFailure: true},
		},
		{
			"missing model precedes backlog",
			admissionState{Lifecycle: running, Limited: true, Limit: 1, Started: true, ReadyBacklog: true},
			admissionDecision{Status: "running", Reason: modelUnavailable, Pause: true, ResumeOnFailure: true},
		},
		{
			"running task keeps its slot when limit falls",
			admissionState{Lifecycle: running, Limited: true, Limit: 1, Running: 2, Started: true, Ready: true, ReadyBacklog: true},
			admissionDecision{Status: "running"},
		},
		{
			"unlimited does not wait for a model",
			admissionState{Lifecycle: running, ReadyBacklog: true},
			admissionDecision{Status: "running", ResumeOnFailure: true},
		},
		{
			"revival changes terminal status",
			admissionState{Lifecycle: LifecycleSnapshot{Status: "timeout"}, Started: true},
			admissionDecision{Status: "running", Pause: true, ResumeOnFailure: true},
		},
		{
			"existing engine barrier survives failure",
			admissionState{Lifecycle: running, Started: true, EnginePaused: true},
			admissionDecision{Status: "running", Pause: true},
		},
		{
			"queued loops require admission",
			admissionState{Lifecycle: LifecycleSnapshot{Status: "running", Queued: true}, Started: true, Limited: true, Ready: true, Limit: 1, Running: 1},
			admissionDecision{Status: "running", Reason: atCapacity, Pause: true},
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
	registry.write(func(w registryWriter) {
		for _, h := range []Handle{last, third, second, first} {
			w.Put(h)
		}
		w.Put(NewHandle(dto.TaskInfo{ID: "3"}, LifecycleSnapshot{}, LLMState{}, nil))
		w.Put(NewHandle(dto.TaskInfo{ID: "4"}, LifecycleSnapshot{Queued: true, Paused: true}, LLMState{}, nil))
		w.Put(NewHandle(dto.TaskInfo{ID: "5"}, LifecycleSnapshot{Queued: true, Status: "done"}, LLMState{}, nil))
	})
	require.Equal(t, []Handle{first, second, third, last}, registry.PromotionCandidates())
}
