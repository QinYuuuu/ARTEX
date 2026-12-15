package traffic

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Autumn-27/artex/builder/store/database/sqlite"
)

// EvidenceExchange exposes complete captured bodies only during the callback.
// Readers are closed before releasing the writer lock, so host deletion cannot
// remove a blob between its index lookup and its evidence copy.
type EvidenceExchange struct {
	ID, URL, Method, ContentType string
	TS                           int64
	Status                       int
	ReqHead, RespHead            string
	ReqLen, RespLen              int64
	ReqHash, RespHash            string
	Request, Response            io.Reader
}

func (t *recorder) ReadEvidence(ctx context.Context, ids []string, consume func(EvidenceExchange) error) error {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := t.readEvidence(ctx, id, consume); err != nil {
			return fmt.Errorf("流量 %s: %w", id, err)
		}
	}
	return nil
}

func (t *recorder) readEvidence(ctx context.Context, id string, consume func(EvidenceExchange) error) error {
	item, err := t.bodies.Get(ctx, id)
	if err != nil {
		return err
	}
	e := EvidenceExchange{ID: id, TS: item.TS, URL: item.URL, Method: item.Method, Status: item.Status,
		ContentType: item.ContentType, ReqLen: int64(item.ReqLen), RespLen: int64(item.RespLen),
		ReqHead: item.ReqHead, RespHead: item.RespHead}
	if !item.HasBody {
		legacy := item.Path
		if legacy == "" {
			return sqlite.ErrNoBody
		}
		r, err := t.files.OpenLegacyRequest(legacy)
		if err != nil {
			return err
		}
		defer r.Close()
		p, err := t.files.OpenLegacyResponse(legacy)
		if err != nil {
			return err
		}
		defer p.Close()
		e.ReqHead, e.Request, err = splitLegacyEvidence(r)
		if err != nil {
			return err
		}
		e.RespHead, e.Response, err = splitLegacyEvidence(p)
		if err != nil {
			return err
		}
		return consume(e)
	}
	e.Request = bytes.NewReader(item.ReqBody)
	e.Response = bytes.NewReader(item.RespBody)
	if item.ReqBlob != "" {
		f, _, err := t.files.OpenBlob(item.ReqBlob)
		if err != nil {
			return err
		}
		defer f.Close()
		e.Request = f
		e.ReqHash = item.ReqBlob
	}
	if item.RespBlob != "" {
		f, _, err := t.files.OpenBlob(item.RespBlob)
		if err != nil {
			return err
		}
		defer f.Close()
		e.Response = f
		e.RespHash = item.RespBlob
	}
	return consume(e)
}

func splitLegacyEvidence(r io.Reader) (string, io.Reader, error) {
	b := bufio.NewReader(r)
	var head strings.Builder
	for {
		line, err := b.ReadString('\n')
		if line == "\n" || line == "\r\n" {
			return head.String(), b, nil
		}
		head.WriteString(line)
		if head.Len() > 1<<20 {
			return "", nil, errors.New("旧流量报文头过大")
		}
		if errors.Is(err, io.EOF) {
			return head.String(), b, nil
		}
		if err != nil {
			return "", nil, err
		}
	}
}
