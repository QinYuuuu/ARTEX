package task

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestCreateAndLaunchPublishesBeforePreparationAndReleasesBeforeAdmission(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "queued", true: "admission failure"}[failed], func(t *testing.T) {
			s, store, settings := admissionFixture(t)
			nodes := s.Nodes.(*mockdb.MockExplorationNodeStore)
			r := &taskRegistry{data: s.Runs.Index, execution: &execution{
				Scheduler: s, initializer: initializer{nodes: nodes},
			}}
			row := &db.Task{ID: 7, ExplorationID: 70, Status: "running"}
			in := dto.TaskCreation{Description: "child", Goal: "goal", ParentRef: "3", Spawned: true, SeedFirstIntent: true}
			var admissionErr error
			if failed {
				admissionErr = errors.New("admission failed")
			} else {
				activities := mockdb.NewMockExplorationActivityStore(t)
				activities.EXPECT().AppendActivity(int64(70), mock.Anything).Return(int64(1), nil).Once()
				s.Events.Activities = activities
			}
			now := time.Now()
			mock.InOrder(
				store.EXPECT().CreateTaskWithOptions("child", "goal", in.Options).Return(row, nil).Once(),
				store.EXPECT().SetParentRef(int64(7), "3").Run(func(int64, string) {
					require.Equal(t, "7", r.ActiveID())
					require.Equal(t, "3", r.Get("7").Info.ParentRef)
				}).Return(errors.New("parent write failed")).Once(),
				nodes.EXPECT().AddIntent(int64(70), mock.Anything, 8, []int64(nil), "seed").Run(func(int64, map[string]any, int, []int64, string) {
					require.EqualValues(t, 1, s.Runs.InflightCount("7"))
				}).Return(0, errors.New("seed failed")).Once(),
				settings.EXPECT().GetSetting("task_concurrency_enabled").Run(func(string) {
					require.EqualValues(t, 1, s.Runs.InflightCount("7"), "only scheduler admission holds a slot")
				}).Return("true", true, nil).Once(),
				settings.EXPECT().GetSetting("task_concurrency_limit").Return("1", true, nil).Once(),
				store.EXPECT().ApplyTaskAdmission(int64(7), "running", true, "bootstrap", false, "running").Return(
					db.TaskAdmissionState{QueuedAt: &now, QueueMode: "bootstrap"}, admissionErr,
				).Once(),
			)
			snapshot, err := r.CreateAndLaunch(in)
			require.NoError(t, err)
			require.Equal(t, "7", snapshot.Info.ID)
			require.Equal(t, !failed, snapshot.Lifecycle.Queued)
			require.Zero(t, s.Runs.InflightCount("7"))
		})
	}
}

func TestCreateAndLaunchReturnsCommittedTaskWhenDeleting(t *testing.T) {
	s, store, _ := admissionFixture(t)
	r := &taskRegistry{data: s.Runs.Index, execution: &execution{Scheduler: s}}
	in := dto.TaskCreation{Spawned: true, ParentRef: "3", SeedFirstIntent: true}
	store.EXPECT().CreateTaskWithOptions("", "", in.Options).Return(&db.Task{ID: 7}, nil).Once()
	store.EXPECT().SetParentRef(int64(7), "3").Run(func(int64, string) {
		require.True(t, s.BeginDelete("7"))
	}).Return(nil).Once()
	snapshot, err := r.CreateAndLaunch(in)
	require.NoError(t, err)
	require.Equal(t, "7", snapshot.Info.ID)
	require.Zero(t, s.Runs.InflightCount("7"))
}
