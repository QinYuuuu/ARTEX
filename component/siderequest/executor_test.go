package siderequest

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/norma/llm"
)

type fakeExecutor struct {
	ProviderFunc func(dto.SideQuestionModel) (llm.Provider, error)
	RunFunc      func(context.Context, context.CancelFunc, dto.SideRequest, dto.SideQuestionParent, llm.Provider, dto.SideQuestionSnapshot, string)
}

func (f fakeExecutor) Provider(m dto.SideQuestionModel) (llm.Provider, error) {
	return f.ProviderFunc(m)
}
func (f fakeExecutor) Run(ctx context.Context, cancel context.CancelFunc, e dto.SideRequest, p dto.SideQuestionParent, provider llm.Provider, snap dto.SideQuestionSnapshot, question string) {
	f.RunFunc(ctx, cancel, e, p, provider, snap, question)
}
