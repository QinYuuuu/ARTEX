package tasks

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestPrepareGoalMessages(t *testing.T) {
	registry := registryWithTask(t, "7")
	registry.EXPECT().BeginOperation("7").Return(nil, false).Times(3)
	s := &service{registry: registry}
	for action, want := range map[string]string{
		"add": "任务正在删除,无法新增目标", "edit": "任务正在删除,无法修改目标", "delete": "任务正在删除,无法删除目标",
	} {
		_, err := s.PrepareGoal(t.Context(), "7", action)
		require.EqualError(t, err, want)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Conflict, app.Kind)
	}
}

func TestGoalValidation(t *testing.T) {
	s := &service{}
	_, err := s.AddGoal(t.Context(), "7", dto.GoalInput{Text: "  "})
	require.EqualError(t, err, "目标内容不能为空")
	_, err = s.EditGoal(t.Context(), "7", 1, dto.GoalInput{Text: "  "})
	require.EqualError(t, err, "目标内容不能为空")
}

func TestListGoalsUsesTaskExploration(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().ExplorationID("7").Return(70, true).Times(3)
	store := mockdb.NewMockExplorationNodeStore(t)
	s := &service{registry: registry, nodes: func(expID int64) db.ExplorationNodeStore {
		require.EqualValues(t, 70, expID)
		return store
	}}

	created := time.Date(2026, 12, 12, 9, 10, 11, 123, time.FixedZone("offset", 8*3600))
	store.EXPECT().ListByKind(db.KindGoal, 10000).Return([]*db.Node{
		{ID: 42, Payload: []byte(`{"text":"first","vulnclass":"authz"}`), State: "open", Origin: "human", CreatedAt: created},
		{ID: 5, Payload: []byte(`{`), State: "met", Origin: "system", CreatedAt: created},
	}, nil).Once()
	got, err := s.ListGoals(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, []dto.Goal{
		{ID: "42", Text: "first", VulnClass: "authz", State: "open", Origin: "human", TS: "2026-12-12T09:10:11+08:00"},
		{ID: "5", State: "met", Origin: "system", TS: "2026-12-12T09:10:11+08:00"},
	}, got)

	store.EXPECT().ListByKind(db.KindGoal, 10000).Return(nil, nil).Once()
	got, err = s.ListGoals(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, []dto.Goal{}, got)

	failure := errors.New("query failed")
	store.EXPECT().ListByKind(db.KindGoal, 10000).Return(nil, failure).Once()
	got, err = s.ListGoals(t.Context(), "7")
	require.ErrorIs(t, err, failure)
	require.Nil(t, got)
}

func TestListGoalsRequiresExactTaskAndStore(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	s := &service{registry: registry}
	for _, id := range []string{"", "active", "007", " 7 ", "8"} {
		registry.EXPECT().ExplorationID(id).Return(0, false).Once()
		_, err := s.ListGoals(t.Context(), id)
		require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
	}
	registry.EXPECT().ExplorationID("7").Return(70, true).Once()
	s.nodes = func(int64) db.ExplorationNodeStore { return nil }
	_, err := s.ListGoals(t.Context(), "7")
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)
}

func TestDeleteGoalOnlyNotifiesAfterSuccess(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	var events []string
	notify := func(text string) { events = append(events, "notify "+text) }
	s := &service{registry: registry, nodes: func(expID int64) db.ExplorationNodeStore {
		require.EqualValues(t, 70, expID)
		return store
	}}
	registry.EXPECT().GoalDeletionTarget("7").Return(70, notify, true).Times(2)
	node := &db.Node{Kind: db.KindGoal, Payload: []byte(`{"text":"original"}`)}
	store.EXPECT().GetNode(int64(42)).Return(node, nil).Times(2)
	failure := errors.New("delete failed")
	store.EXPECT().DeleteGoal(int64(42)).Return(failure).Once()
	require.ErrorIs(t, s.DeleteGoal(t.Context(), "7", 42), failure)
	require.Empty(t, events)

	store.EXPECT().DeleteGoal(int64(42)).RunAndReturn(func(int64) error {
		events = append(events, "delete")
		return nil
	}).Once()
	require.NoError(t, s.DeleteGoal(t.Context(), "7", 42))
	require.Equal(t, []string{"delete", "notify original"}, events)
}

func TestDeleteGoalRejectsMissingTaskOrInvalidNode(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	s := &service{registry: registry}
	registry.EXPECT().GoalDeletionTarget("7").Return(0, nil, false).Once()
	require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), s.DeleteGoal(t.Context(), "7", 42))

	registry.EXPECT().GoalDeletionTarget("7").Return(70, func(string) { t.Fatal("unexpected notification") }, true).Times(4)
	s.nodes = func(int64) db.ExplorationNodeStore { return nil }
	var app *apperrors.Error
	require.ErrorAs(t, s.DeleteGoal(t.Context(), "7", 42), &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)

	store := mockdb.NewMockExplorationNodeStore(t)
	s.nodes = func(int64) db.ExplorationNodeStore { return store }
	failure := errors.New("read failed")
	store.EXPECT().GetNode(int64(42)).Return(nil, failure).Once()
	require.ErrorIs(t, s.DeleteGoal(t.Context(), "7", 42), failure)
	for _, node := range []*db.Node{nil, {Kind: db.KindFact}} {
		store.EXPECT().GetNode(int64(42)).Return(node, nil).Once()
		require.Equal(t, apperrors.New(apperrors.NotFound, "目标不存在"), s.DeleteGoal(t.Context(), "7", 42))
	}
}

func TestEditGoalPublishesBeforeReadback(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	s := &service{registry: registry, nodes: func(expID int64) db.ExplorationNodeStore {
		require.EqualValues(t, 70, expID)
		return store
	}}
	var events []string
	publish := func(oldText, newText string) {
		require.Equal(t, "original", oldText)
		require.Equal(t, "edited", newText)
		events = append(events, "publish")
	}
	registry.EXPECT().GoalEditTarget("7").Return(70, publish, true).Times(3)
	original := &db.Node{Kind: db.KindGoal, Payload: []byte(`{"text":"original"}`)}
	in := dto.GoalInput{Text: " edited ", VulnClass: " authz "}
	failure := errors.New("write failed")
	store.EXPECT().GetNode(int64(42)).Return(original, nil).Once()
	store.EXPECT().UpdateGoalPayload(int64(42), "edited", "authz").Return(failure).Once()
	_, err := s.EditGoal(t.Context(), "7", 42, in)
	require.ErrorIs(t, err, failure)
	require.Empty(t, events)

	for _, missing := range []bool{false, true} {
		events = nil
		store.EXPECT().GetNode(int64(42)).Return(original, nil).Once()
		store.EXPECT().UpdateGoalPayload(int64(42), "edited", "authz").RunAndReturn(func(int64, string, string) error {
			events = append(events, "update")
			return nil
		}).Once()
		store.EXPECT().GetNode(int64(42)).RunAndReturn(func(int64) (*db.Node, error) {
			events = append(events, "readback")
			if missing {
				return nil, errors.New("read failed")
			}
			return &db.Node{ID: 42, Kind: db.KindGoal, State: "open", Payload: []byte(`{"text":"stored","vulnclass":"authz"}`)}, nil
		}).Once()
		got, err := s.EditGoal(t.Context(), "7", 42, in)
		require.Equal(t, []string{"update", "publish", "readback"}, events)
		if missing {
			require.EqualError(t, err, "目标更新后读取失败")
		} else {
			require.NoError(t, err)
			require.Equal(t, "stored", got.Text)
			require.Equal(t, "authz", got.VulnClass)
			require.Equal(t, "open", got.State)
		}
	}
}

func TestEditGoalRejectsMissingTaskAndNonGoal(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	s := &service{registry: registry, nodes: func(int64) db.ExplorationNodeStore { return store }}
	in := dto.GoalInput{Text: "change"}
	registry.EXPECT().GoalEditTarget("7").Return(0, nil, false).Once()
	_, err := s.EditGoal(t.Context(), "7", 42, in)
	require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)
	registry.EXPECT().GoalEditTarget("7").Return(70, nil, true).Once()
	store.EXPECT().GetNode(int64(42)).Return(&db.Node{Kind: db.KindFact}, nil).Once()
	_, err = s.EditGoal(t.Context(), "7", 42, in)
	require.Equal(t, apperrors.New(apperrors.NotFound, "目标不存在"), err)
}

func TestAddGoalLinksBeforePublishingAndReadingBack(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	store := mockdb.NewMockExplorationNodeStore(t)
	s := &service{registry: registry, nodes: func(expID int64) db.ExplorationNodeStore {
		require.EqualValues(t, 70, expID)
		return store
	}}
	var events []string
	registry.EXPECT().GoalAdditionTarget("7").Return(70, func(text string) {
		require.Equal(t, "goal", text)
		events = append(events, "publish")
	}, true).Once()
	payload := map[string]any{"text": "goal", "vulnclass": "authz"}
	store.EXPECT().AddGoal(payload, "human").RunAndReturn(func(map[string]any, string) (int64, error) {
		events = append(events, "insert")
		return 42, nil
	}).Once()
	store.EXPECT().OriginFactID().RunAndReturn(func() (int64, error) {
		events = append(events, "origin")
		return 9, nil
	}).Once()
	edges := mockdb.NewMockExplorationEdgeStore(t)
	s.edges = func(id int64) db.ExplorationEdgeStore { require.EqualValues(t, 70, id); return edges }
	edges.EXPECT().Link(int64(9), db.RelSpawns, int64(42)).RunAndReturn(func(int64, string, int64) error {
		events = append(events, "link")
		return errors.New("link failed")
	}).Once()
	store.EXPECT().GetNode(int64(42)).RunAndReturn(func(int64) (*db.Node, error) {
		events = append(events, "readback")
		return &db.Node{ID: 42, Kind: db.KindGoal, State: "open", Origin: "human",
			Payload: []byte(`{"text":"stored","vulnclass":"authz"}`)}, nil
	}).Once()

	got, err := s.AddGoal(t.Context(), "7", dto.GoalInput{Text: " goal ", VulnClass: " authz "})
	require.NoError(t, err)
	require.Equal(t, []string{"insert", "origin", "link", "publish", "readback"}, events)
	require.Equal(t, "42", got.ID)
	require.Equal(t, "stored", got.Text)
	require.Equal(t, "authz", got.VulnClass)
	require.Equal(t, "human", got.Origin)
}

func TestAddGoalFailureBoundaries(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	s := &service{registry: registry}
	in := dto.GoalInput{Text: " goal ", VulnClass: " "}
	registry.EXPECT().GoalAdditionTarget("7").Return(0, nil, false).Once()
	_, err := s.AddGoal(t.Context(), "7", in)
	require.Equal(t, apperrors.New(apperrors.NotFound, "task not found"), err)

	var published []string
	registry.EXPECT().GoalAdditionTarget("7").Return(70, func(text string) {
		published = append(published, text)
	}, true).Times(3)
	s.nodes = func(int64) db.ExplorationNodeStore { return nil }
	_, err = s.AddGoal(t.Context(), "7", in)
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, apperrors.Unavailable, app.Kind)

	store := mockdb.NewMockExplorationNodeStore(t)
	s.nodes = func(int64) db.ExplorationNodeStore { return store }
	payload := map[string]any{"text": "goal"}
	failure := errors.New("insert failed")
	store.EXPECT().AddGoal(payload, "human").Return(0, failure).Once()
	_, err = s.AddGoal(t.Context(), "7", in)
	require.ErrorIs(t, err, failure)
	require.Empty(t, published)

	store.EXPECT().AddGoal(payload, "human").Return(42, nil).Once()
	store.EXPECT().OriginFactID().Return(0, errors.New("no origin")).Once()
	store.EXPECT().GetNode(int64(42)).Return(nil, errors.New("read failed")).Once()
	_, err = s.AddGoal(t.Context(), "7", in)
	require.EqualError(t, err, "目标写入后读取失败")
	require.Equal(t, []string{"goal"}, published)
}
