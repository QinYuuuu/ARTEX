package exploration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	explorationcomponent "github.com/Autumn-27/artex/component/exploration"
	"github.com/Autumn-27/artex/config"
)

type Handler struct{ queries component.Exploration }

func New(cfg *config.Config, dataDir string) (*Handler, error) {
	s, err := explorationcomponent.New(cfg, dataDir)
	if err != nil {
		return nil, err
	}
	return &Handler{queries: s}, nil
}

func atoiDefault(v string, fallback int) int {
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func csvValues(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func activityQuery(r *http.Request) dto.ExplorationActivityQuery {
	q := r.URL.Query()
	in := dto.ExplorationActivityQuery{Task: q.Get("task"), Since: int64(atoiDefault(q.Get("since"), 0)), Limit: atoiDefault(q.Get("limit"), 300)}
	if n, err := strconv.ParseInt(q.Get("intent"), 10, 64); err == nil {
		in.Intent = &n
	}
	return in
}

func (h *Handler) Frontier(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.Frontier(r.Context(), r.URL.Query().Get("task"), atoiDefault(r.URL.Query().Get("limit"), 100))
	respond(w, 200, out, err)
}

func (h *Handler) Intents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := h.queries.Intents(r.Context(), dto.ExplorationIntentQuery{Task: q.Get("task"), Limit: atoiDefault(q.Get("limit"), 300), Before: int64(atoiDefault(q.Get("before"), 0)), Paged: q.Get("before") != "" || q.Get("page") != ""})
	if out.Paged {
		respond(w, 200, out, err)
	} else {
		respond(w, 200, out.Items, err)
	}
}

func (h *Handler) Graph(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.Graph(r.Context(), r.URL.Query().Get("task"))
	respond(w, 200, out, err)
}

func (h *Handler) Nodes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := h.queries.Nodes(r.Context(), dto.ExplorationNodeQuery{Task: q.Get("task"), Page: atoiDefault(q.Get("page"), 1), Size: atoiDefault(q.Get("size"), 20), Kinds: csvValues(q.Get("kind")), States: csvValues(q.Get("state")), Query: q.Get("q"), Asc: q.Get("order") == "asc"})
	respond(w, 200, out, err)
}

func (h *Handler) Activity(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.Activity(r.Context(), activityQuery(r))
	respond(w, 200, out, err)
}

func (h *Handler) History(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := h.queries.History(r.Context(), dto.ExplorationHistoryQuery{Task: q.Get("task"), Session: q.Get("session"), Before: int64(atoiDefault(q.Get("before"), 0)), Limit: atoiDefault(q.Get("limit"), 200)})
	respond(w, 200, out, err)
}

func (h *Handler) Detail(w http.ResponseWriter, r *http.Request) {
	seq, _ := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	out, err := h.queries.Detail(r.Context(), r.URL.Query().Get("task"), seq)
	respond(w, 200, map[string]string{"detail": out}, err)
}

func (h *Handler) Tokens(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.Tokens(r.Context(), r.URL.Query().Get("task"))
	respond(w, 200, out, err)
}

func (h *Handler) MainSessions(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.MainSessions(r.Context(), r.URL.Query().Get("task"))
	respond(w, 200, out, err)
}

func (h *Handler) NewMainSession(w http.ResponseWriter, r *http.Request) {
	out, err := h.queries.NewMainSession(r.Context(), r.URL.Query().Get("task"))
	respond(w, 200, out, err)
}

func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) {
	in := activityQuery(r)
	task, err := h.queries.PrepareStream(r.Context(), in.Task)
	if err != nil {
		writeError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming unsupported"})
		return
	}
	if n, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); err == nil {
		in.Since = n
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	initial := true
	err = h.queries.Stream(r.Context(), task, in, func(a *dto.Activity) error {
		if a == nil {
			if !initial {
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return err
				}
			}
			initial = false
		} else {
			b, _ := json.Marshal(a)
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", a.Seq, b); err != nil {
				return err
			}
		}
		flusher.Flush()
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("[activity/stream] task=%s: %v", task.ID, err)
	}
}
