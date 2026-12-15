package intercept

import (
	"context"
	"errors"
	"fmt"

	llmclient "github.com/Autumn-27/artex/builder/llm/client"
	"github.com/Autumn-27/artex/common/dto"
)

// review selects the effective profile, sends one request through Builder, and
// converts its raw response into a business decision. Failure policy stays in Judge.
func (i *engine) review(ctx context.Context, profileID int64, prompt string, input dto.InterceptReviewInput) (dto.InterceptDecision, error) {
	if profileID == 0 {
		if profile, err := i.profiles.ActiveProfile(); err == nil && profile != nil {
			profileID = profile.ID
		}
	}
	if profileID == 0 {
		return dto.InterceptDecision{}, fmt.Errorf("未配置可用的裁判模型")
	}
	text, err := i.models.Complete(ctx, profileID, prompt, input)
	if errors.Is(err, llmclient.ErrReviewModelUnavailable) {
		err = fmt.Errorf("裁判模型 profile %d 不可用", profileID)
	}
	if err != nil {
		return dto.InterceptDecision{ProfileID: profileID}, err
	}
	return ReviewDecision(profileID, text)
}
