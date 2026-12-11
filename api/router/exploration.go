package router

import (
	"github.com/Autumn-27/artex/api/handler"
	"net/http"
)

func registerExplorationRoutes(mux *http.ServeMux, h handler.ExplorationHandler) {
	mux.HandleFunc("GET /api/exploration/frontier", h.Frontier)
	mux.HandleFunc("GET /api/exploration/intents", h.Intents)
	mux.HandleFunc("GET /api/exploration/graph", h.Graph)
	mux.HandleFunc("GET /api/exploration/nodes", h.Nodes)
	mux.HandleFunc("GET /api/exploration/activity", h.Activity)
	mux.HandleFunc("GET /api/exploration/activity/history", h.History)
	mux.HandleFunc("GET /api/exploration/main-sessions", h.MainSessions)
	mux.HandleFunc("POST /api/exploration/main-session/new", h.NewMainSession)
	mux.HandleFunc("GET /api/exploration/activity/stream", h.Stream)
	mux.HandleFunc("GET /api/exploration/activity/{seq}", h.Detail)
	mux.HandleFunc("GET /api/exploration/tokens", h.Tokens)
	mux.HandleFunc("GET /api/exploration/findings", h.Findings)
	mux.HandleFunc("GET /api/exploration/findings/groups", h.FindingGroups)
	mux.HandleFunc("GET /api/exploration/findings/asset-tree", h.FindingAssetTree)
	mux.HandleFunc("GET /api/exploration/findings/stats", h.FindingStats)
	mux.HandleFunc("GET /api/exploration/findings/export", h.ExportFindings)
	mux.HandleFunc("GET /api/exploration/findings/{id}", h.GetFinding)
	mux.HandleFunc("GET /api/exploration/findings/{id}/lineage", h.FindingLineage)
	mux.HandleFunc("PATCH /api/exploration/findings/{id}", h.PatchFinding)
	mux.HandleFunc("DELETE /api/exploration/findings/{id}", h.DeleteFinding)
	mux.HandleFunc("POST /api/exploration/findings/{id}/deepen", h.DeepenFinding)
	mux.HandleFunc("POST /api/exploration/findings/{id}/retests", h.StartFindingRetest)
	mux.HandleFunc("GET /api/exploration/findings/{id}/retests", h.FindingRetests)
	mux.HandleFunc("GET /api/exploration/findings/retests/active", h.ActiveFindingRetests)
	registerFindingTraffic(mux, h)
}
