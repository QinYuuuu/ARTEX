package traffic

import (
	"context"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) Exchange(ctx context.Context, id string) (dto.TrafficDetail, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.TrafficDetail{}, err
	}
	if id == "" {
		return dto.TrafficDetail{}, apperrors.New(apperrors.Invalid, "missing id")
	}
	item, err := s.bodies.Get(ctx, id)
	if err != nil {
		return dto.TrafficDetail{}, apperrors.New(apperrors.NotFound, err.Error())
	}
	if item.HasBody {
		return dto.TrafficDetail{
			Request:  assembleRaw(item.ReqHead, item.ReqBody, item.ReqBlob, item.ReqLen),
			Response: assembleRaw(item.RespHead, item.RespBody, item.RespBlob, item.RespLen),
		}, nil
	}
	if strings.TrimSpace(item.Path) == "" {
		return dto.TrafficDetail{}, apperrors.New(apperrors.NotFound, fmt.Sprintf("exchange %s 无正文记录", id))
	}
	// Legacy details historically tolerate missing files on either side.
	req, _ := s.files.ReadLegacyRequest(item.Path)
	resp, _ := s.files.ReadLegacyResponse(item.Path)
	return dto.TrafficDetail{Request: string(req), Response: string(resp)}, nil
}

// assembleRaw rebuilds one side's raw HTTP text: head, blank line, body. A body
// that spilled to the blob store shows its inline preview followed by the blob
// pointer, so the reader can see what it is and fetch the rest by hash.
func assembleRaw(head string, body []byte, blob string, total int) string {
	var b strings.Builder
	b.WriteString(head)
	b.WriteByte('\n')
	b.Write(body)
	if blob != "" {
		fmt.Fprintf(&b, "\n…[truncated] @blob sha256:%s (len=%d)", blob, total)
	}
	return b.String()
}
