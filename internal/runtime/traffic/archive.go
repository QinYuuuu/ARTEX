package traffic

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/Autumn-27/artex/builder/store/database/sqlite"
)

// archiveSnapshot is the portable traffic subset embedded in one task archive.
// Large content-addressed bodies are copied alongside this manifest rather than
// base64-encoded, preserving deduplication and allowing the tar writer to stream.
type archiveSnapshot struct {
	Version   int               `json:"version"`
	Exchanges []sqlite.Exchange `json:"exchanges"`
	Blobs     []string          `json:"blobs"`
}

// ExportHosts writes an exact-host snapshot to dir. It holds the traffic writer
// lock while reading SQLite and blobs, so each body and its index row come from
// one consistent point in time.
func (t *recorder) ExportHosts(hosts []string, dir string) (int64, error) {
	if t == nil || len(hosts) == 0 {
		return 0, nil
	}
	if err := t.files.PrepareArchive(dir); err != nil {
		return 0, err
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	unique := uniqueArchiveHosts(hosts)
	snapshot := archiveSnapshot{Version: 1}
	blobs := map[string]struct{}{}
	err := t.bodies.ForHosts(unique, func(row sqlite.StoredExchange) error {
		item := row.Exchange
		if !row.HasBody {
			req, readErr := t.files.ReadLegacyRequest(row.Path)
			if readErr != nil && !os.IsNotExist(readErr) {
				return readErr
			}
			resp, readErr := t.files.ReadLegacyResponse(row.Path)
			if readErr != nil && !os.IsNotExist(readErr) {
				return readErr
			}
			item.ReqHead, item.RespHead = string(req), string(resp)
		}
		for _, hash := range []string{item.ReqBlob, item.RespBlob} {
			if hash != "" {
				blobs[hash] = struct{}{}
			}
		}
		snapshot.Exchanges = append(snapshot.Exchanges, item)
		return nil
	})
	if err != nil {
		return 0, err
	}
	for hash := range blobs {
		snapshot.Blobs = append(snapshot.Blobs, hash)
	}
	sort.Strings(snapshot.Blobs)
	if err := t.files.ExportBlobs(dir, snapshot.Blobs); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return 0, err
	}
	if err := t.files.WriteManifest(dir, raw); err != nil {
		return 0, err
	}
	return int64(len(snapshot.Exchanges)), nil
}

// ImportArchive imports only missing exchange IDs. Current hot rows always win,
// and repeated restore attempts are safe after a partial external failure.
func (t *recorder) ImportArchive(dir string) (int64, error) {
	if t == nil {
		return 0, nil
	}
	raw, err := t.files.ReadManifest(dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var snapshot archiveSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return 0, err
	}
	if snapshot.Version != 1 {
		return 0, fmt.Errorf("unsupported traffic archive version %d", snapshot.Version)
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if err := t.files.ImportBlobs(dir, snapshot.Blobs); err != nil {
		return 0, err
	}
	return t.exchanges.Import(snapshot.Exchanges)
}

func uniqueArchiveHosts(hosts []string) []string {
	seen := make(map[string]struct{}, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" {
			continue
		}
		if _, exists := seen[host]; exists {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	sort.Strings(out)
	return out
}
