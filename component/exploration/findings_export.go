package exploration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/Autumn-27/artex/builder/file/finding"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func (s *service) ExportFindings(ctx context.Context, in dto.FindingExportQuery) (dto.FindingDownload, error) {
	var out dto.FindingDownload
	var filter db.FindingFilter
	var ids []int64
	switch in.Scope {
	case "selected":
		if len(in.IDs) == 0 {
			return out, apperrors.New(apperrors.Invalid, "no findings selected")
		}
		ids = in.IDs
	case "all":
	case "filtered", "":
		filter = findingFilter(in.Filter)
	default:
		return out, apperrors.New(apperrors.Invalid, "bad scope: "+in.Scope)
	}
	if err := s.FindingsReady(ctx); err != nil {
		return out, err
	}
	rows, err := s.findings.ListFindingsForExport(filter, ids)
	if err != nil {
		return out, err
	}
	stage, err := os.MkdirTemp("", "artex-finding-export-")
	if err != nil {
		return out, err
	}
	retained := false
	defer func() {
		if !retained {
			_ = os.RemoveAll(stage)
		}
	}()
	if err = s.evidence.StageFindingsExport(ctx, rows, stage, in.Format == "md-zip"); err != nil {
		return out, evidenceError(err)
	}
	artifacts := finding.New(stage)
	now := time.Now()
	stamp := now.Format("20060102-150405")
	var data []byte
	var ext string
	switch in.Format {
	case "md-single":
		ext = "md"
		out.ContentType = "text/markdown; charset=utf-8"
		data = []byte(artifacts.Markdown(rows, now))
	case "md-zip":
		ext = "zip"
		out.ContentType = "application/zip"
		out.Range = true
	case "csv":
		ext = "csv"
		out.ContentType = "text/csv; charset=utf-8"
		data = artifacts.CSV(rows)
	case "json":
		ext = "json"
		out.ContentType = "application/json; charset=utf-8"
		for _, row := range rows {
			for i := range row.TrafficBindings {
				row.TrafficBindings[i].Snapshot.ReqHead = ""
				row.TrafficBindings[i].Snapshot.RespHead = ""
			}
		}
		data, err = json.MarshalIndent(s.findingDTOs(rows), "", "  ")
		if err != nil {
			return out, err
		}
		data = append(data, '\n')
	default:
		return out, apperrors.New(apperrors.Invalid, "bad format: "+in.Format)
	}
	path := filepath.Join(stage, "findings."+ext)
	if out.Range {
		err = artifacts.BuildZip(path, rows, now)
	} else {
		err = os.WriteFile(path, data, 0600)
	}
	if err != nil {
		return out, err
	}
	file, err := os.Open(path)
	if err != nil {
		return out, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return out, err
	}
	out.Size = info.Size()
	out.Filename = "findings-" + stamp + "." + ext
	out.Modified = now
	out.ID = s.downloads.Open(ctx, file, func() { _ = os.RemoveAll(stage) })
	retained = true
	return out, nil
}

func (s *service) ReadFindingDownload(ctx context.Context, id uint64, size int) ([]byte, error) {
	return s.downloads.Read(ctx, id, size)
}

func (s *service) SeekFindingDownload(ctx context.Context, id uint64, offset int64, whence int) (int64, error) {
	return s.downloads.Seek(ctx, id, offset, whence)
}

func (s *service) CloseFindingDownload(id uint64) { s.downloads.Close(id) }
