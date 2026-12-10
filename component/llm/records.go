package llm

import (
	"context"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) Records(ctx context.Context, f dto.LLMRecordFilter) (dto.LLMRecordPage, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.LLMRecordPage{}, err
	}
	rows, total, err := s.store.ListLLMRecords(f.Model, f.Session, f.Task, f.Page, f.Size)
	if err != nil {
		return dto.LLMRecordPage{}, err
	}
	out := dto.LLMRecordPage{Records: make([]dto.LLMRecord, 0, len(rows)), Total: total}
	for _, r := range rows {
		out.Records = append(out.Records, dto.LLMRecord(r))
	}
	return out, nil
}

func (s *service) Record(ctx context.Context, id int64) (*dto.LLMRecord, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	row, err := s.store.GetLLMRecord(id)
	if err != nil {
		return nil, apperrors.New(apperrors.NotFound, "not found")
	}
	if row == nil {
		return nil, nil
	}
	out := dto.LLMRecord(*row)
	return &out, nil
}

func (s *service) DeleteRecords(ctx context.Context, task string) (int64, error) {
	task = strings.TrimSpace(task)
	if task == "" {
		return 0, apperrors.New(apperrors.Invalid, "missing task")
	}
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	return s.store.DeleteLLMRecords(task)
}

func (s *service) RecordTasks(ctx context.Context) ([]dto.LLMTask, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.LLMTasks()
	if err != nil {
		return nil, err
	}
	var out []dto.LLMTask // The existing task picker returns null when empty.
	for _, r := range rows {
		out = append(out, dto.LLMTask(r))
	}
	return out, nil
}

func (s *service) TokenByModel(ctx context.Context, task string) ([]dto.ModelTokenStat, error) {
	task = strings.TrimSpace(task)
	if task == "" {
		return nil, apperrors.New(apperrors.Invalid, "missing task")
	}
	out := []dto.ModelTokenStat{}
	if s.store == nil {
		return out, nil
	}
	rows, err := s.store.TokenByModel(task)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out = append(out, dto.ModelTokenStat(r))
	}
	return out, nil
}
