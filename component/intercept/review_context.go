package intercept

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
)

const reviewTextLimit = 4000

// BuildReviewInput includes only the current call and explicitly selected background.
func BuildReviewInput(ctx context.Context, tool string, arguments json.RawMessage) (dto.InterceptReviewInput, error) {
	if !json.Valid(arguments) {
		return dto.InterceptReviewInput{}, fmt.Errorf("工具参数不是有效 JSON")
	}
	in := dto.InterceptReviewInput{Version: 4, Tool: tool, Arguments: append(json.RawMessage(nil), arguments...)}
	if dir, background, ok := interceptruntime.ReviewEnvironment(ctx); ok {
		in.WorkingDir = dir
		if background.Source == dto.InterceptBackgroundUserMessage && strings.TrimSpace(background.Text) != "" {
			var cut bool
			background.Text, cut = interceptruntime.Bounded(background.Text, reviewTextLimit)
			background.Truncated = background.Truncated || cut
			in.Background = &background
		}
	}
	return in, nil
}
