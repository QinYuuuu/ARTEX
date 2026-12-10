package contracts

import (
	"strings"
	"time"
)

// Release is the metadata shared by update checking and package installation.
type Release struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	Draft       bool           `json:"draft"`
	Prerelease  bool           `json:"prerelease"`
	PublishedAt time.Time      `json:"published_at"`
	HTMLURL     string         `json:"html_url"`
	Assets      []ReleaseAsset `json:"assets"`
}

type ReleaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	APIURL string `json:"url"`
	Size   int64  `json:"size"`
}

func (r *Release) FindAsset(name string) (ReleaseAsset, bool) {
	for _, asset := range r.Assets {
		if strings.EqualFold(asset.Name, name) {
			return asset, true
		}
	}
	return ReleaseAsset{}, false
}

// UpdateCheckInput contains request-time facts, not service dependencies.
type UpdateCheckInput struct {
	Current    string
	Proxy      string
	OS         string
	Arch       string
	InDocker   bool
	HasBackup  bool
	BootNotice string
	RolledBack bool
}

type UpdateCheckResult struct {
	Current    string `json:"current"`
	Mode       string `json:"mode"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	HasBackup  bool   `json:"has_backup"`
	Repo       string `json:"repo"`
	BootNotice string `json:"boot_notice"`
	RolledBack bool   `json:"rolled_back"`
	Error      string `json:"error,omitempty"`
	*ReleaseUpdateInfo
}

// The embedded result is absent when fetching fails. On success, false flags
// and empty release notes remain present, matching the existing HTTP contract.
type ReleaseUpdateInfo struct {
	Latest         string `json:"latest"`
	Notes          string `json:"notes"`
	HTMLURL        string `json:"html_url"`
	PublishedAt    string `json:"published_at,omitempty"`
	Asset          string `json:"asset"`
	AssetAvailable bool   `json:"asset_available"`
	Size           *int64 `json:"size,omitempty"`
	Comparable     bool   `json:"comparable"`
	HasUpdate      bool   `json:"has_update"`
	Reason         string `json:"reason,omitempty"`
}
