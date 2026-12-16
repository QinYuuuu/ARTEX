package tool

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func kind(t *testing.T, err error, want apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, want, app.Kind)
}

func TestListStatisticsAreBestEffort(t *testing.T) {
	for _, failure := range []error{nil, errors.New("offline")} {
		store := mockdb.NewMockToolStore(t)
		stats := mockdb.NewMockStatisticsStore(t)
		archives := mockdb.NewMockTaskArchiveStore(t)
		s := &service{store: store, statistics: stats, archives: archives}
		store.EXPECT().ListTools(mock.Anything).Return([]*db.Tool{{Key: "demo", Agents: []string{}}}, nil).Once()
		stats.EXPECT().ToolUsageCounts().Return(map[string]int{"demo": 4}, failure).Once()
		if failure == nil {
			archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
		}
		items, err := s.List(t.Context())
		require.NoError(t, err)
		require.Len(t, items, 1)
		if failure == nil {
			require.Equal(t, 4, items[0].Calls)
		} else {
			require.Zero(t, items[0].Calls)
		}
		require.Equal(t, []string{}, items[0].Agents)
	}
	store := mockdb.NewMockToolStore(t)
	stats := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	store.EXPECT().ListTools(mock.Anything).Return(nil, nil).Once()
	stats.EXPECT().ToolUsageCounts().Return(nil, nil).Once()
	archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
	out, err := (&service{store: store, statistics: stats, archives: archives}).List(t.Context())
	require.NoError(t, err)
	require.NotNil(t, out)
	require.Empty(t, out)
}

func TestCustomValidationAndPathKey(t *testing.T) {
	store := mockdb.NewMockToolStore(t)
	s := &service{store: store}
	for _, in := range []dto.CustomToolInput{{Key: "BAD", Kind: "shell"}, {Key: "demo", Kind: "unknown"}, {Key: "demo", Kind: "http"}} {
		_, err := s.CreateCustom(t.Context(), in)
		kind(t, err, apperrors.Invalid)
	}
	store.EXPECT().GetTool(mock.Anything, "existing").Return(&db.Tool{Key: "existing", System: true}, nil).Once()
	_, err := s.CreateCustom(t.Context(), dto.CustomToolInput{Key: "existing", Kind: "shell"})
	kind(t, err, apperrors.Conflict)
	in := dto.CustomToolInput{Key: " demo ", Kind: "shell", Description: "environment hint", Enabled: true}
	store.EXPECT().GetTool(mock.Anything, "demo").Return(nil, errors.New("lookup failed")).Once()
	store.EXPECT().CreateCustomTool(mock.Anything, mock.MatchedBy(func(row *db.Tool) bool {
		return row.Key == "demo" && row.Description == in.Description && row.Kind == in.Kind
	})).Return(nil).Once()
	name, err := s.CreateCustom(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, "demo", name)
	store.EXPECT().UpdateCustomTool(mock.Anything, mock.MatchedBy(func(row *db.Tool) bool { return row.Key == "path_key" && row.Kind == "shell" })).Return(nil).Once()
	require.NoError(t, s.UpdateCustom(t.Context(), dto.Tool{Key: "path_key"}, in))
	kind(t, s.UpdateCustom(t.Context(), dto.Tool{System: true}, in), apperrors.Invalid)
}

func TestPrepareUpdateAndUnavailable(t *testing.T) {
	s := &service{}
	_, err := s.PrepareUpdate(t.Context(), "missing", false)
	kind(t, err, apperrors.Unavailable)
	store := mockdb.NewMockToolStore(t)
	s.store = store
	store.EXPECT().GetTool(mock.Anything, "missing").Return(nil, nil).Twice()
	_, err = s.PrepareUpdate(t.Context(), "missing", false)
	kind(t, err, apperrors.NotFound)
	_, err = s.PrepareUpdate(t.Context(), "missing", true)
	kind(t, err, apperrors.Invalid)
	store.EXPECT().GetTool(mock.Anything, "builtin").Return(&db.Tool{Key: "builtin", System: true}, nil).Once()
	_, err = s.PrepareUpdate(t.Context(), "builtin", true)
	kind(t, err, apperrors.Invalid)
}

func TestUpdateResetAndDetection(t *testing.T) {
	store := mockdb.NewMockToolStore(t)
	settings := mockdb.NewMockSettingsStore(t)
	s := &service{store: store, settings: settings, catalog: []dto.ToolDefaults{{Key: "builtin", Description: "default", Agents: []string{"auto"}}}}
	store.EXPECT().UpdateTool(mock.Anything, "demo", "edited", json.RawMessage(nil), json.RawMessage("null"), false).Return(nil).Once()
	require.NoError(t, s.Update(t.Context(), dto.Tool{Key: "demo"}, dto.ToolUpdate{Description: "edited"}))
	store.EXPECT().UpsertToolForce(mock.Anything, "builtin", "default", json.RawMessage(nil), json.RawMessage(`["auto"]`)).Return(nil).Once()
	require.NoError(t, s.Reset(t.Context(), "builtin"))
	kind(t, s.Reset(t.Context(), "missing"), apperrors.NotFound)
	s.detectPython = func() string { return "" }
	_, err := s.DetectPython(t.Context())
	kind(t, err, apperrors.NotFound)
	s.detectPython = func() string { return "/example/python" }
	settings.EXPECT().SetSetting("python_interpreter", "/example/python").Return(nil).Once()
	path, err := s.DetectPython(t.Context())
	require.NoError(t, err)
	require.Equal(t, "/example/python", path)
}

func TestCustomTestUsesRequestContextAndDeadline(t *testing.T) {
	store := mockdb.NewMockToolStore(t)
	s := &service{store: store}
	for _, name := range []string{"shell", "unknown"} {
		_, err := s.TestCustom(t.Context(), dto.ToolTestInput{Kind: name})
		kind(t, err, apperrors.Invalid)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.testCustom = func(got context.Context, in dto.ToolTestInput) dto.ToolTestResult {
		require.ErrorIs(t, got.Err(), context.Canceled)
		deadline, ok := got.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), 10*time.Minute)
		require.NotNil(t, in.Params)
		require.Equal(t, "http", in.Kind)
		return dto.ToolTestResult{Output: "runtime result", IsError: true}
	}
	out, err := s.TestCustom(ctx, dto.ToolTestInput{Kind: "http"})
	require.NoError(t, err)
	require.Equal(t, dto.ToolTestResult{Output: "runtime result", IsError: true}, out)
}

func TestResetPreservesCatalogOrderAndAgentEncoding(t *testing.T) {
	store := mockdb.NewMockToolStore(t)
	s := &service{store: store, catalog: []dto.ToolDefaults{
		{Key: "shared", Description: "builtin", Schema: json.RawMessage("{}"), Agents: []string{}},
		{Key: "shared", Description: "host"},
		{Key: "unassigned"},
	}}
	store.EXPECT().UpsertToolForce(mock.Anything, "shared", "builtin", json.RawMessage("{}"), json.RawMessage("[]")).
		Run(func(_ context.Context, _, _ string, schema, _ json.RawMessage) {
			schema[0] = '!'
		}).Return(nil).Twice()
	for range 2 {
		require.NoError(t, s.Reset(t.Context(), "shared"))
	}
	store.EXPECT().UpsertToolForce(mock.Anything, "unassigned", "", json.RawMessage(nil), json.RawMessage("null")).Return(nil).Once()
	require.NoError(t, s.Reset(t.Context(), "unassigned"))
}
