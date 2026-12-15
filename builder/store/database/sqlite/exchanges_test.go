package sqlite

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostsAndDeletionMatching(t *testing.T) {
	store := NewExchangeStore(openTrafficDB(t))
	for i, host := range []string{"api.test", "api.test.org", "api.test", "other.test"} {
		require.NoError(t, store.Record(Exchange{ID: strconv.Itoa(i), Host: host, TS: int64(i)}, host))
	}
	hosts, err := store.Hosts()
	require.NoError(t, err)
	require.Equal(t, []HostCount{{Host: "other.test", Count: 1}, {Host: "api.test", Count: 2}, {Host: "api.test.org", Count: 1}}, hosts)
	matches, err := store.MatchingHosts("api.test")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"api.test", "api.test.org"}, matches)
	stage, err := store.StageDeleteHost("api.test")
	require.NoError(t, err)
	require.EqualValues(t, 3, stage.Deleted())
	require.NoError(t, stage.Rollback())
	stage, err = store.StageDeleteExact([]string{"api.test", "api.test"})
	require.NoError(t, err)
	require.EqualValues(t, 2, stage.Deleted())
	require.NoError(t, stage.Commit())
	hosts, err = store.Hosts()
	require.NoError(t, err)
	require.Equal(t, []HostCount{{Host: "other.test", Count: 1}, {Host: "api.test.org", Count: 1}}, hosts)
}

func TestFullTextSearchMatchesBodies(t *testing.T) {
	tr := NewExchangeStore(openTrafficDB(t))
	const host = "api.example.com"
	require.NoError(t, tr.Record(Exchange{ID: "login", Host: host, URL: "http://api.example.com/login"}, "password P@ssw0rd 内网测试账号 invalid credentials"))
	require.NoError(t, tr.Record(Exchange{ID: "health", Host: host, URL: "http://api.example.com/health"}, "status ok"))
	hits := func(term string) int {
		t.Helper()
		rows, err := tr.Query(host, "", "", term, 0, 10)
		if err != nil {
			t.Fatalf("按正文搜索 %q 出错：%v", term, err)
		}
		return len(rows)
	}
	if n := hits("password"); n != 1 {
		t.Fatalf("搜 password 命中 %d 条，应为 1", n)
	}
	// Substring inside a token — the default unicode61 tokenizer cannot do this.
	if n := hits("ssw0r"); n != 1 {
		t.Fatalf("搜子串 ssw0r 命中 %d 条，应为 1", n)
	}
	if n := hits("内网测试"); n != 1 {
		t.Fatalf("搜中文命中 %d 条，应为 1", n)
	}
	if n := hits("nonexistent-marker"); n != 0 {
		t.Fatalf("无关关键词命中 %d 条，应为 0", n)
	}

	// Too-short terms are reported, not silently treated as "no match".
	if _, err := tr.Query(host, "", "", "ab", 0, 10); err == nil {
		t.Fatal("两字符正文关键词应返回明确错误")
	}

	rows, total, err := tr.Page(PageQuery{Query: "invalid credentials", RespMin: -1, RespMax: -1}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(rows) != 1 {
		t.Fatalf("正文关键词命中 total=%d rows=%d，应为 1/1", total, len(rows))
	}
	// Metadata matching still works alongside it.
	if _, total, err := tr.Page(PageQuery{Query: "health", RespMin: -1, RespMax: -1}, 0, 100); err != nil || total != 1 {
		t.Fatalf("URL 关键词 total=%d err=%v，应为 1", total, err)
	}
}

// TestPageFiltersAndSort covers the issue #177 additions: status-class/exact
// filtering, response-size bounds, path (url_template) filtering, and
// server-side sorting by resp_len.
func TestPageFiltersAndSort(t *testing.T) {

	tr := NewExchangeStore(openTrafficDB(t))
	for _, item := range []Exchange{
		{ID: "a", URLTemplate: "/api/users", Status: 200, RespLen: 10},
		{ID: "b", URLTemplate: "/api/admin", Status: 404, RespLen: 100},
		{ID: "c", URLTemplate: "/api/users/1", Status: 500, RespLen: 50},
	} {
		require.NoError(t, tr.Record(item, item.URLTemplate))
	}

	// Status class band.
	if rows, _, err := tr.Page(PageQuery{Status: "4xx", RespMin: -1, RespMax: -1}, 0, 100); err != nil || len(rows) != 1 || rows[0].Status != 404 {
		t.Fatalf("status=4xx 应命中 1 条 404，得 %d 条 err=%v", len(rows), err)
	}
	// Exact status.
	if rows, _, err := tr.Page(PageQuery{Status: "500", RespMin: -1, RespMax: -1}, 0, 100); err != nil || len(rows) != 1 || rows[0].Status != 500 {
		t.Fatalf("status=500 应命中 1 条，得 %d 条 err=%v", len(rows), err)
	}
	// Response-size lower bound (>=60 keeps only the 100-byte row).
	if rows, _, err := tr.Page(PageQuery{RespMin: 60, RespMax: -1}, 0, 100); err != nil || len(rows) != 1 || rows[0].RespLen != 100 {
		t.Fatalf("resp_min=60 应命中 1 条 100B，得 %d 条 err=%v", len(rows), err)
	}
	// Path (url_template) filter narrows to the /api/admin exchange.
	if rows, _, err := tr.Page(PageQuery{Path: "/api/admin", RespMin: -1, RespMax: -1}, 0, 100); err != nil || len(rows) != 1 || rows[0].Status != 404 {
		t.Fatalf("path=/api/admin 应命中 1 条，得 %d 条 err=%v", len(rows), err)
	}
	// Sort by response length, ascending then descending.
	asc, _, err := tr.Page(PageQuery{RespMin: -1, RespMax: -1, Sort: "resp_len", Order: "asc"}, 0, 100)
	if err != nil || len(asc) != 3 {
		t.Fatalf("resp_len asc 应返回 3 条，得 %d 条 err=%v", len(asc), err)
	}
	if asc[0].RespLen != 10 || asc[1].RespLen != 50 || asc[2].RespLen != 100 {
		t.Fatalf("resp_len asc 顺序错误：%d,%d,%d", asc[0].RespLen, asc[1].RespLen, asc[2].RespLen)
	}
	desc, _, err := tr.Page(PageQuery{RespMin: -1, RespMax: -1, Sort: "resp_len", Order: "desc"}, 0, 100)
	if err != nil || len(desc) != 3 || desc[0].RespLen != 100 || desc[2].RespLen != 10 {
		t.Fatalf("resp_len desc 顺序错误 err=%v", err)
	}
}

func TestQueryMatchesHostAndPort(t *testing.T) {
	store := NewExchangeStore(openTrafficDB(t))
	for _, item := range []Exchange{
		{ID: "a", Host: "api.example.com", URL: "http://api.example.com:8082/admin"},
		{ID: "b", Host: "api.example.com", URL: "http://api.example.com:8088/admin"},
		{ID: "c", Host: "2001:db8::1", URL: "http://[2001:db8::1]:8443/admin"},
	} {
		require.NoError(t, store.Record(item, item.URL))
	}
	for _, tc := range []struct {
		host, port string
		want       int
	}{
		{"api.example.com", "", 2}, {"api.example.com", "8082", 1}, {"api.example.com", "8088", 1}, {"2001:db8::1", "8443", 1},
	} {
		rows, err := store.Query(tc.host, tc.port, "", "", 0, 10)
		require.NoError(t, err)
		require.Len(t, rows, tc.want)
	}
}
