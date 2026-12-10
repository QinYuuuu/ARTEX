package taskarchive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	mockio "github.com/Autumn-27/artex/_mocks/io"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestWriteTaskArchiveLLMRecords(t *testing.T) {
	payload := strings.Repeat("quoted: \"value\"\n", 64*1024)
	empty := ""
	want := []dto.TaskArchiveLLMRecord{{ID: 1, RawRequest: &payload}, {ID: 3, RawResponse: &empty}, {ID: 7}}
	records := make(chan dto.TaskArchiveLLMRecord, len(want))
	for _, row := range want {
		records <- row
	}
	close(records)
	var output bytes.Buffer
	require.NoError(t, (&service{}).writeArchiveLLMRecords(t.Context(), &output, records))
	decoder := json.NewDecoder(&output)
	for _, expected := range want {
		var row dto.TaskArchiveLLMRecord
		require.NoError(t, decoder.Decode(&row))
		require.Equal(t, expected, row)
	}
	var extra dto.TaskArchiveLLMRecord
	require.ErrorIs(t, decoder.Decode(&extra), io.EOF)
}

func TestWriteTaskArchiveLLMRecordsFailures(t *testing.T) {
	failure := errors.New("write failed")
	for _, name := range []string{"write error", "short row", "short newline"} {
		t.Run(name, func(t *testing.T) {
			writer := mockio.NewMockWriter(t)
			want := error(io.ErrShortWrite)
			switch name {
			case "write error":
				writer.EXPECT().Write(mock.Anything).Return(0, failure).Once()
				want = failure
			case "short row":
				writer.EXPECT().Write(mock.Anything).RunAndReturn(func(p []byte) (int, error) { return len(p) - 1, nil }).Once()
			case "short newline":
				writer.EXPECT().Write(mock.MatchedBy(func(p []byte) bool { return len(p) > 1 })).RunAndReturn(func(p []byte) (int, error) { return len(p), nil }).Once()
				writer.EXPECT().Write([]byte("\n")).Return(0, nil).Once()
			}
			records := make(chan dto.TaskArchiveLLMRecord, 1)
			records <- dto.TaskArchiveLLMRecord{ID: 1}
			close(records)
			require.ErrorIs(t, (&service{}).writeArchiveLLMRecords(t.Context(), writer, records), want)
		})
	}
}

func TestWriteTaskArchiveLLMRecordsCancellationAndEmpty(t *testing.T) {
	records := make(chan dto.TaskArchiveLLMRecord)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, (&service{}).writeArchiveLLMRecords(ctx, io.Discard, records), context.Canceled)
	close(records)
	var output bytes.Buffer
	require.NoError(t, (&service{}).writeArchiveLLMRecords(t.Context(), &output, records))
	require.Empty(t, output.Bytes())
	require.Error(t, (&service{}).writeArchiveLLMRecords(t.Context(), nil, records))
}
