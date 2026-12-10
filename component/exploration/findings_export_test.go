package exploration

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	"github.com/stretchr/testify/require"
)

type stagingEvidence struct {
	evidenceStore
	stage func(string) error
}

func (s stagingEvidence) StageFindingsExport(_ context.Context, _ []*db.DBFinding, path string, _ bool) error {
	return s.stage(path)
}

func TestFindingExportsAndCleanup(t *testing.T) {
	for _, format := range []string{"json", "csv", "md-single", "md-zip"} {
		t.Run(format, func(t *testing.T) {
			store := mockdb.NewMockFindingStore(t)
			var stage string
			rows := []*db.DBFinding{{ID: 9007199254740993, Name: "example", VulnClass: "fixture", Severity: "low", TrafficBindings: []db.FindingTrafficBinding{}}}
			store.EXPECT().ListFindingsForExport(db.FindingFilter{}, []int64{9007199254740993}).Return(rows, nil).Once()
			s := &service{findings: store, downloads: explorationruntime.Get(), evidence: stagingEvidence{stage: func(path string) error { stage = path; return nil }}}
			out, err := s.ExportFindings(t.Context(), dto.FindingExportQuery{Scope: "selected", Format: format, IDs: []int64{9007199254740993}})
			require.NoError(t, err)
			t.Cleanup(func() { s.CloseFindingDownload(out.ID) })
			var data []byte
			for {
				b, err := s.ReadFindingDownload(t.Context(), out.ID, 32768)
				data = append(data, b...)
				if errors.Is(err, io.EOF) {
					break
				}
				require.NoError(t, err)
			}
			require.NotEmpty(t, data)
			if format == "json" {
				var got []dto.Finding
				require.NoError(t, json.Unmarshal(data, &got))
				require.Equal(t, "9007199254740993", got[0].ID)
				require.Equal(t, "pending", got[0].Status)
			}
			if format == "md-zip" {
				archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
				require.NoError(t, err)
				require.Len(t, archive.File, 1)
				require.True(t, out.Range)
			} else {
				require.False(t, out.Range)
			}
			s.CloseFindingDownload(out.ID)
			_, err = os.Stat(stage)
			require.True(t, os.IsNotExist(err), "export staging must be removed")
		})
	}
}

func TestFindingExportStagingFailureCleansFiles(t *testing.T) {
	store := mockdb.NewMockFindingStore(t)
	store.EXPECT().ListFindingsForExport(db.FindingFilter{}, []int64(nil)).Return([]*db.DBFinding{}, nil).Once()
	var stage string
	s := &service{findings: store, evidence: stagingEvidence{stage: func(path string) error { stage = path; return db.ErrEvidenceConflict }}}
	_, err := s.ExportFindings(t.Context(), dto.FindingExportQuery{Scope: "all", Format: "json"})
	require.ErrorContains(t, err, db.ErrEvidenceConflict.Error())
	_, err = os.Stat(stage)
	require.True(t, os.IsNotExist(err))
}
