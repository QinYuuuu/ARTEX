// Package chatmentions owns chat-reference search validation and results.
package chatmentions

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

type service struct {
	store     db.ChatMentionStore
	findings  db.FindingStore
	assets    db.AssetStore
	companies db.CompanyStore
}

func New(cfg *config.Config) (component.ChatMentions, error) {
	return &service{
		store:     db.NewChatMentionStore(),
		findings:  db.NewFindingStore(),
		assets:    db.NewAssetStore(),
		companies: db.NewCompanyStore(),
	}, nil
}

func (s *service) Search(ctx context.Context, in dto.ChatMentionSearch) (dto.ChatMentionPage, error) {
	in.Query = strings.TrimSpace(in.Query)
	if (in.Kind != "" && !db.ValidChatMentionKind(in.Kind)) || utf8.RuneCountInString(in.Query) > 200 {
		return dto.ChatMentionPage{}, apperrors.New(apperrors.Invalid, "引用类型无效或搜索关键词超过 200 字")
	}
	page, err := s.store.Search(ctx, in.Kind, in.Query, in.Cursor)
	if err != nil {
		switch {
		case errors.Is(err, db.ErrInvalidChatMentionCursor):
			return dto.ChatMentionPage{}, apperrors.New(apperrors.Invalid, err.Error())
		case errors.Is(err, db.ErrChatMentionUnavailable):
			return dto.ChatMentionPage{}, apperrors.New(apperrors.Unavailable, err.Error())
		default:
			return dto.ChatMentionPage{}, err
		}
	}
	out := dto.ChatMentionPage{NextCursor: page.NextCursor}
	if page.Items != nil {
		out.Items = make([]dto.ChatMention, len(page.Items))
		for i, item := range page.Items {
			out.Items[i] = dto.ChatMention{Kind: item.Kind, ID: item.ID, Label: item.Label, Description: item.Description}
		}
	}
	return out, nil
}
