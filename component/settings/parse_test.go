package settings

import "testing"

func TestParseNotifyDigestMinutes(t *testing.T) {
	for _, raw := range []string{"", " \n", "invalid", "0", "-1", "1.5", "99999999999999999999999"} {
		if got := parseNotifyDigestMinutes(raw); got != 30 {
			t.Errorf("parse(%q) = %d, want fallback 30", raw, got)
		}
	}
	for raw, want := range map[string]int{"1": 1, " 7\n": 7, "+8": 8, "1441": 1441} {
		if got := parseNotifyDigestMinutes(raw); got != want {
			t.Errorf("parse(%q) = %d, want %d", raw, got, want)
		}
	}
}

func TestWebSearchBackendReadAndUpdateNormalization(t *testing.T) {
	for _, tc := range []struct{ raw, stored, updated string }{
		{"", "ddgs", "ddgs"}, {" \n", " \n", "ddgs"},
		{" tavily ", " tavily ", "tavily"}, {"custom", "custom", "custom"},
		{"DeepSeek", "DeepSeek", "DeepSeek"},
	} {
		if got := parseWebSearchBackend(tc.raw); got != tc.stored {
			t.Errorf("stored(%q) = %q, want %q", tc.raw, got, tc.stored)
		}
		if got := normalizeWebSearchBackend(tc.raw); got != tc.updated {
			t.Errorf("updated(%q) = %q, want %q", tc.raw, got, tc.updated)
		}
	}
}

func TestWebSearchSwitchRequiresOnlyItsOwnKey(t *testing.T) {
	for _, tc := range []struct {
		backend, brave, tavily string
		want                   bool
	}{
		{"ddgs", "", "", true}, {"deepseek", "", "", true}, {"custom", "", "", true},
		{"brave-free", "", "saved", false}, {"brave-free", " \n", "", false},
		{"brave-free", " saved ", "", true}, {"tavily", "saved", "", false},
		{"tavily", "", " \n", false}, {"tavily", "", " saved ", true},
	} {
		if got := webSearchEnabled(true, tc.backend, tc.brave, tc.tavily); got != tc.want {
			t.Errorf("enabled backend %q: got %v, want %v", tc.backend, got, tc.want)
		}
		if webSearchEnabled(false, tc.backend, tc.brave, tc.tavily) {
			t.Errorf("disabled backend %q was re-enabled", tc.backend)
		}
	}
}
