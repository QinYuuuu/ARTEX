package db

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
)

const archiveLLMRecordPageSize = 32

func (d *taskArchiveStoreImpl) archiveLLMRecords(ctx context.Context, tx bun.Tx, taskID int64, output chan<- dto.TaskArchiveLLMRecord) ([]dto.TaskArchiveLLMRecord, int64, error) {
	records := []dto.TaskArchiveLLMRecord{}
	var afterID, count int64
	for {
		rows, err := d.archiveLLMRecordPage(ctx, tx, taskID, afterID)
		if err != nil {
			return nil, 0, fmt.Errorf("read llm_records: %w", err)
		}
		for _, row := range rows {
			if output == nil {
				records = append(records, row)
			} else {
				select {
				case output <- row:
				case <-ctx.Done():
					return nil, 0, ctx.Err()
				}
			}
			afterID = row.ID
			count++
		}
		if len(rows) < archiveLLMRecordPageSize {
			break
		}
	}
	return records, count, nil
}

func (d *taskArchiveStoreImpl) archiveLLMRecordPage(ctx context.Context, tx bun.Tx, taskID, afterID int64) ([]dto.TaskArchiveLLMRecord, error) {
	rows := []dto.TaskArchiveLLMRecord{}
	err := tx.NewSelect().Model(&rows).ModelTableExpr("llm_records AS task_archive_llm_record").
		Where("task_id = ?", strconv.FormatInt(taskID, 10)).Where("id > ?", afterID).
		Order("id").Limit(archiveLLMRecordPageSize).Scan(ctx)
	if err != nil {
		return nil, err
	}
	return rows, nil
}
