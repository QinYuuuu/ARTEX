package traffic

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	"github.com/Autumn-27/artex/builder/trafficproxy"
	"github.com/Autumn-27/artex/db"
)

// record persists one exchange entirely in SQLite: metadata, bodies and the
// full-text index. Nothing is written to a per-request directory — only bodies
// above maxInlineBody spill to the content-addressed blob store.
func (t *recorder) record(f trafficproxy.Exchange) {
	// The write lock covers blob + index writes, so DeleteHost (and its blob GC)
	// can run under the same lock without racing a concurrent record.
	t.wmu.Lock()
	defer t.wmu.Unlock()
	n := t.seq.Add(1)
	now := time.Now()
	id := fmt.Sprintf("%d-%04d", now.Unix(), n%10000)

	// Bodies are spilled before the transaction opens: blob writes are filesystem
	// work and must not sit inside the SQLite write lock.
	reqB := t.spill(f.ReqBody, f.ReqType)
	respB := t.spill(f.RespBody, f.RespType)

	item := sqlite.Exchange{
		ID: id, TS: now.Unix(), Host: f.Host, Method: f.Method, URLTemplate: db.TemplatePath(f.EscapedPath), URL: f.URL,
		Status: f.Status, ContentType: f.RespType, ReqLen: len(f.ReqBody), RespLen: len(f.RespBody),
		ReqHead: f.ReqHead, ReqBody: reqB.inline, ReqBlob: reqB.hash,
		RespHead: f.RespHead, RespBody: respB.inline, RespBlob: respB.hash,
	}
	// Index the original text even when the stored body is a preview.
	content := strings.Join([]string{f.URL, f.ReqHead, reqB.index, f.RespHead, respB.index}, "\n")
	if err := t.exchanges.Record(item, content); err != nil {
		log.Printf("[traffic] 记录 %s 失败：%v", f.URL, err)
	}
}
