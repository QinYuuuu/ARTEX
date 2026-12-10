package chat

import (
	"net/http"

	"github.com/Autumn-27/artex/common/dto"
)

func (h *Handler) SearchMentions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	page, err := h.mentions.Search(r.Context(), dto.ChatMentionSearch{
		Kind: query.Get("kind"), Query: query.Get("q"), Cursor: query.Get("cursor"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
