package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	mockstore "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/workspace"
	filestore "github.com/Autumn-27/artex/builder/file/workspace"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func testService(t *testing.T) (*service, *mockstore.MockStore) {
	t.Helper()
	store := mockstore.NewMockStore(t)
	return &service{root: filepath.Join(t.TempDir(), "workspace"), store: store}, store
}

func TestListNormalizesAndSortsEntries(t *testing.T) {
	s, store := testService(t)
	store.EXPECT().Stat(s.root).Return(filestore.Record{Dir: true}, nil)
	store.EXPECT().List(s.root).Return([]filestore.Record{
		{Name: "z.txt", Size: 4, MTime: 1234567890123},
		{Name: "B.txt"}, {Name: "a.txt"}, {Name: "z-dir", Dir: true}, {Name: "A-dir", Dir: true},
	}, nil)
	out, err := s.List(context.Background(), " /nested/.. ")
	require.NoError(t, err)
	require.Empty(t, out.Path)
	var names []string
	for _, entry := range out.Entries {
		names = append(names, entry.Name)
		require.Equal(t, entry.Name, entry.Path)
	}
	require.Equal(t, []string{"A-dir", "z-dir", "a.txt", "B.txt", "z.txt"}, names)
	require.Equal(t, int64(1234567890123), out.Entries[4].MTime)
}

func TestReadClassifiesContentAndAvoidsOversizeRead(t *testing.T) {
	for _, tc := range []struct {
		name          string
		size          int64
		data          []byte
		binary, large bool
	}{
		{name: "empty"},
		{name: "text", size: 6, data: []byte("你好")},
		{name: "nul", size: 3, data: []byte{'a', 0, 'b'}, binary: true},
		{name: "invalid utf8", size: 1, data: []byte{0xff}, binary: true},
		{name: "exact limit", size: maxRead, data: []byte("text")},
		{name: "oversize", size: maxRead + 1, binary: true, large: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store := testService(t)
			path := filepath.Join(s.root, "file")
			store.EXPECT().Stat(path).Return(filestore.Record{Size: tc.size}, nil)
			if !tc.large {
				store.EXPECT().Read(path).Return(tc.data, nil).Once()
			}
			out, err := s.Read(context.Background(), "file")
			require.NoError(t, err)
			require.Equal(t, "file", out.Path)
			require.Equal(t, tc.size, out.Size)
			require.Equal(t, tc.binary, out.Binary)
			require.Equal(t, tc.large, out.TooLarge)
			if tc.binary {
				require.Nil(t, out.Content)
			} else {
				require.NotNil(t, out.Content)
				require.Equal(t, string(tc.data), *out.Content)
			}
		})
	}
}

func TestRootMutationsAreRejectedWithoutStorage(t *testing.T) {
	for _, path := range []string{"", "/", "a/.."} {
		t.Run(path, func(t *testing.T) {
			s, _ := testService(t)
			_, err := s.Write(context.Background(), path, "content")
			require.EqualError(t, err, "非法路径")
			_, err = s.Mkdir(context.Background(), path)
			require.EqualError(t, err, "非法路径")
			require.EqualError(t, s.Delete(context.Background(), path), "不能删除工作区根目录")
		})
	}
}

func TestWorkspaceErrorContracts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		info    filestore.Record
		statErr error
		call    func(*service) error
		kind    apperrors.Kind
		message string
	}{
		{"list missing", filestore.Record{}, errors.New("stat failed"), func(s *service) error { _, err := s.List(context.Background(), "file"); return err }, apperrors.NotFound, "路径不存在"},
		{"list file", filestore.Record{}, nil, func(s *service) error { _, err := s.List(context.Background(), "file"); return err }, apperrors.Invalid, "不是目录"},
		{"read directory", filestore.Record{Dir: true}, nil, func(s *service) error { _, err := s.Read(context.Background(), "file"); return err }, apperrors.Invalid, "是目录，不能作为文件读取"},
		{"read missing", filestore.Record{}, errors.New("stat failed"), func(s *service) error { _, err := s.Read(context.Background(), "file"); return err }, apperrors.NotFound, "文件不存在"},
		{"write directory", filestore.Record{Dir: true}, nil, func(s *service) error { _, err := s.Write(context.Background(), "file", ""); return err }, apperrors.Invalid, "目标是目录"},
		{"delete missing", filestore.Record{}, errors.New("stat failed"), func(s *service) error { return s.Delete(context.Background(), "file") }, apperrors.NotFound, "路径不存在"},
		{"download directory", filestore.Record{Dir: true}, nil, func(s *service) error { _, err := s.Download(context.Background(), "file"); return err }, apperrors.NotFound, "文件不存在"},
		{"upload to file", filestore.Record{}, nil, func(s *service) error { _, err := s.PrepareUpload(context.Background(), "file"); return err }, apperrors.Invalid, "目标目录不存在"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store := testService(t)
			store.EXPECT().Stat(filepath.Join(s.root, "file")).Return(tc.info, tc.statErr)
			err := tc.call(s)
			require.EqualError(t, err, tc.message)
			var app *apperrors.Error
			require.ErrorAs(t, err, &app)
			require.Equal(t, tc.kind, app.Kind)
		})
	}
}

func TestSaveUploadNamesAndFailures(t *testing.T) {
	s, store := testService(t)
	for _, name := range []string{"", ".", ".."} {
		saved, err := s.SaveUpload(context.Background(), "docs", dto.WorkspaceUploadFile{Name: name})
		require.NoError(t, err)
		require.False(t, saved)
	}
	store.EXPECT().SaveUpload("source", filepath.Join(s.root, "docs", "report.txt")).Return(nil).Once()
	saved, err := s.SaveUpload(context.Background(), "docs", dto.WorkspaceUploadFile{Name: "nested/report.txt", TempPath: "source"})
	require.NoError(t, err)
	failure := errors.New("disk full")
	require.True(t, saved)
	store.EXPECT().SaveUpload("source", filepath.Join(s.root, "docs", "fail.txt")).Return(failure).Once()
	saved, err = s.SaveUpload(context.Background(), "docs", dto.WorkspaceUploadFile{Name: "fail.txt", TempPath: "source"})
	require.ErrorIs(t, err, failure)
	require.False(t, saved)
}
