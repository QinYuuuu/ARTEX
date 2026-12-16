package skill

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/skills"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type skillSourceStub struct {
	RootFunc   func() string
	StatusFunc func() (dto.SkillSyncStatus, bool)
	StartFunc  func() error
}

func (s skillSourceStub) Root() string                        { return s.RootFunc() }
func (s skillSourceStub) Status() (dto.SkillSyncStatus, bool) { return s.StatusFunc() }
func (s skillSourceStub) Start() error                        { return s.StartFunc() }

func runtimeFor(snapshot string, status dto.SkillSyncStatus) skillSourceStub {
	return skillSourceStub{RootFunc: func() string { return snapshot }, StatusFunc: func() (dto.SkillSyncStatus, bool) { return status, true }}
}

func requireKind(t *testing.T, err error, kind apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
}

func TestManagedSkillWrites(t *testing.T) {
	s := &service{runtime: runtimeFor("snapshot", dto.SkillSyncStatus{Managed: true})}
	ctx := t.Context()
	for name, run := range map[string]func() error{
		"create":      func() error { _, err := s.Create(ctx, dto.SkillCreate{}); return err },
		"upload":      func() error { _, err := s.Upload(ctx, dto.SkillUpload{}); return err },
		"delete":      func() error { return s.Delete(ctx, "demo") },
		"meta":        func() error { return s.UpdateMeta(ctx, "demo", dto.SkillMeta{}) },
		"write":       func() error { return s.WriteFile(ctx, "demo", "SKILL.md", "new") },
		"mkdir":       func() error { _, err := s.CreateDir(ctx, "demo", "docs"); return err },
		"delete path": func() error { _, err := s.DeletePath(ctx, "demo", "docs"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			err := run()
			requireKind(t, err, apperrors.Conflict)
			require.EqualError(t, err, ManagedMessage)
		})
	}
}

func TestListUsesSnapshotAndBestEffortStatistics(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	stats := mockdb.NewMockStatisticsStore(t)
	s := &service{files: files, statistics: stats, store: mockdb.NewMockSkillStore(t), runtime: runtimeFor("snapshot", dto.SkillSyncStatus{Managed: true})}
	files.EXPECT().WithDirectory("snapshot").Return(files).Twice()
	files.EXPECT().List().Return([]skillfiles.Record{{Name: "demo", Description: "description"}}, nil).Once()
	stats.EXPECT().SkillStats().Return(nil, errors.New("ledger offline")).Once()
	out, err := s.List(t.Context())
	require.NoError(t, err)
	require.True(t, out.ReadOnly)
	require.Equal(t, []dto.SkillFileNode{{Name: "demo", Description: "description", Files: []string{}, Agents: []string{}}}, out.Skills)
	files.EXPECT().Read(filepath.Join("demo", "SKILL.md")).Return([]byte("snapshot content"), nil).Once()
	file, err := s.ReadFile(t.Context(), "demo", "./SKILL.md")
	require.NoError(t, err)
	require.Equal(t, dto.SkillFile{File: "SKILL.md", Content: "snapshot content"}, file)
}

func TestDeletePreservesStoreOrder(t *testing.T) {
	for _, failDB := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "database failure"}[failDB], func(t *testing.T) {
			files := mockfiles.NewMockStore(t)
			database := mockdb.NewMockSkillStore(t)
			s := &service{files: files, store: database, runtime: runtimeFor("root", dto.SkillSyncStatus{})}
			var failure error
			if failDB {
				failure = errors.New("delete failed")
			}
			removeDB := database.EXPECT().DeleteSkillVisibility(mock.Anything, "demo").Return(failure).Once()
			if !failDB {
				files.EXPECT().Remove("demo").Return(nil).Once().NotBefore(removeDB)
			}
			require.ErrorIs(t, s.Delete(t.Context(), "demo"), failure)
		})
	}
	s := &service{runtime: runtimeFor("root", dto.SkillSyncStatus{})}
	requireKind(t, s.Delete(t.Context(), "demo"), apperrors.Unavailable)
}

func TestUsageAndMissing(t *testing.T) {
	database := mockdb.NewMockSkillStore(t)
	stats := mockdb.NewMockStatisticsStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	s := &service{store: database, statistics: stats, archives: archives}
	database.EXPECT().RecentSkillCalls(mock.Anything, "demo", 17).Return(nil, nil).Once()
	calls, err := s.Usage(t.Context(), "demo", 17)
	require.NoError(t, err)
	require.Nil(t, calls)
	requireKind(t, func() error { _, err := s.Usage(t.Context(), "INVALID", 0); return err }(), apperrors.Invalid)
	stats.EXPECT().MissingSkillStats().Return([]dto.SkillStat{{Skill: "missing", Calls: 3}}, nil).Once()
	archives.EXPECT().ArchivedTaskAggregates().Return(nil, nil).Once()
	missing, err := s.Missing(t.Context(), 7)
	require.NoError(t, err)
	require.Equal(t, 3, missing[0].Calls)
}

func TestGitSyncErrorsAndRequestLifetime(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		kind    apperrors.Kind
	}{
		{"accepted", nil, 0}, {"busy", apperrors.ErrSkillSyncBusy, apperrors.Conflict}, {"invalid", errors.New("configuration invalid"), apperrors.Invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := runtimeFor("root", dto.SkillSyncStatus{})
			starts := 0
			runtime.StartFunc = func() error { starts++; return tc.failure }
			s := &service{runtime: runtime}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := s.GitSync(ctx)
			require.Equal(t, 1, starts, "request cancellation must not control the background sync")
			if tc.failure == nil {
				require.NoError(t, err)
			} else {
				requireKind(t, err, tc.kind)
			}
		})
	}
	s := &service{runtime: skillSourceStub{StatusFunc: func() (dto.SkillSyncStatus, bool) { return dto.SkillSyncStatus{}, false }}}
	_, err := s.GitStatus(t.Context())
	requireKind(t, err, apperrors.Unavailable)
}

func TestMetadataPreservesInstructionBody(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	s := &service{files: files, runtime: runtimeFor("root", dto.SkillSyncStatus{})}
	filename := filepath.Join("demo", "SKILL.md")
	raw := "---\nname: demo\ncustom: unchanged\nmcps: old\n---\n# Body\n  keep spacing\n"
	files.EXPECT().Read(filename).Return([]byte(raw), nil).Once()
	mcps := []string{" new ", ""}
	files.EXPECT().Write(filename, []byte("---\nname: demo\ncustom: unchanged\nmcps: new\n---\n# Body\n  keep spacing\n")).Return(nil).Once()
	require.NoError(t, s.UpdateMeta(t.Context(), "demo", dto.SkillMeta{MCPs: &mcps}))
}

func TestSkillCreateValidationAndDefaultBody(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	s := &service{files: files, runtime: runtimeFor("", dto.SkillSyncStatus{})}
	_, err := s.Create(t.Context(), dto.SkillCreate{Name: "Bad Name"})
	require.ErrorIs(t, err, apperrors.ErrSkillCreateName)
	_, err = s.Create(t.Context(), dto.SkillCreate{Name: "demo"})
	require.ErrorIs(t, err, apperrors.ErrSkillDescription)

	in := dto.SkillCreate{Name: "demo", Description: "description"}
	files.EXPECT().Stat("demo").Return(nil).Once()
	_, err = s.Create(t.Context(), in)
	require.ErrorIs(t, err, apperrors.ErrSkillExists)
	files.EXPECT().Stat("demo").Return(os.ErrNotExist).Once()
	files.EXPECT().Create("demo", []byte("---\nname: demo\ndescription: description\n---\n## demo\n\n<!-- Describe step-by-step instructions in Markdown. -->\n\n1. \n2. \n3. \n")).Return(nil).Once()
	name, err := s.Create(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, "demo", name)
}

func TestSkillWriteChecksNameAndExistence(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	s := &service{files: files, runtime: runtimeFor("", dto.SkillSyncStatus{})}
	require.ErrorIs(t, s.WriteFile(t.Context(), "bad/name", "file", ""), apperrors.ErrSkillName)
	files.EXPECT().Stat("missing").Return(os.ErrNotExist).Once()
	requireKind(t, s.WriteFile(t.Context(), "missing", "file", ""), apperrors.NotFound)
	files.EXPECT().Stat("demo").Return(nil).Once()
	files.EXPECT().WriteFile("demo", "docs/file", []byte("new")).Return(nil).Once()
	require.NoError(t, s.WriteFile(t.Context(), "demo", "docs/file", "new"))
}
