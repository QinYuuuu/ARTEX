package taskarchive

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// readTaskArchive joins the database producer and file consumer before returning.
// Database atomicity stays in the Store; file failures cancel its pending reads.
func (s *service) readTaskArchive(taskID int64, writer io.Writer) (*db.TaskArchiveData, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	records := make(chan dto.TaskArchiveLLMRecord, 32)
	var data *db.TaskArchiveData
	var readErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		data, readErr = s.store.ReadTaskArchive(ctx, taskID, records)
	}()
	writeErr := s.writeArchiveLLMRecords(ctx, writer, records)
	if writeErr != nil {
		cancel()
	}
	<-done
	if writeErr != nil {
		return nil, writeErr
	}
	if readErr != nil {
		return nil, readErr
	}
	return data, nil
}

func (s *service) writeArchiveLLMRecords(ctx context.Context, writer io.Writer, records <-chan dto.TaskArchiveLLMRecord) error {
	if writer == nil {
		return errors.New("nil LLM record archive writer")
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case row, ok := <-records:
			if !ok {
				return nil
			}
			raw, err := json.Marshal(row)
			if err != nil {
				return err
			}
			if n, err := writer.Write(raw); err != nil {
				return err
			} else if n != len(raw) {
				return io.ErrShortWrite
			}
			if n, err := io.WriteString(writer, "\n"); err != nil {
				return err
			} else if n != 1 {
				return io.ErrShortWrite
			}
		}
	}
}
