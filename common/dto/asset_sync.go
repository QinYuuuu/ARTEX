package dto

import "encoding/json"

// AssetSyncStatus describes the configured ScopeSentry source without credentials.
type AssetSyncStatus struct {
	Exists     bool     `json:"exists"`
	Configured bool     `json:"configured"`
	Enabled    bool     `json:"enabled"`
	Reachable  bool     `json:"reachable"`
	Tools      []string `json:"tools"`
	URL        *string  `json:"url,omitempty"`
}

type AssetSyncDatasource struct {
	URL    string `json:"url"`
	APIKey string `json:"api_key"`
}

type AssetSyncDatasourceResult struct {
	ID      int64 `json:"id"`
	Enabled bool  `json:"enabled"`
}

type AssetSyncQuery struct {
	Page   int
	Size   int
	Search string
}

type AssetSyncProjects struct {
	Projects json.RawMessage `json:"projects"`
	Tag      map[string]int  `json:"tag"`
}

type AssetSyncTasks struct {
	Tasks json.RawMessage `json:"tasks"`
}

type AssetSyncInput struct {
	Dimension     string   `json:"dimension"`
	Targets       []string `json:"targets"`
	AssetTypes    []string `json:"asset_types"`
	CreateCompany bool     `json:"create_company"`
	PageSize      int      `json:"page_size"`
}

type AssetSyncResult struct {
	Synced    map[string]int `json:"synced"`
	Companies []string       `json:"companies"`
	Warnings  []string       `json:"warnings"`
	Errors    []string       `json:"errors"`
}

// ScopeSentryProject contains source metadata used for company/scope mapping.
type ScopeSentryProject struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

type ScopeSentryAssetQuery struct {
	Type   string
	Filter map[string]any
	Page   int
	Size   int
}
