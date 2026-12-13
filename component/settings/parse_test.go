package settings

import "testing"

func TestParsePositiveSettings(t *testing.T) {
	for _, parser := range []struct {
		name     string
		parse    func(string) int
		fallback int
	}{
		{"workers", parseWorkers, 3},
		{"concurrency", parseConcurrencyLimit, 5},
		{"digest", parseNotifyDigestMinutes, 30},
	} {
		t.Run(parser.name, func(t *testing.T) {
			for _, raw := range []string{"", " \n", "invalid", "0", "-1", "1.5", "99999999999999999999999"} {
				if got := parser.parse(raw); got != parser.fallback {
					t.Errorf("parse(%q) = %d, want fallback %d", raw, got, parser.fallback)
				}
			}
			for _, tc := range []struct {
				raw  string
				want int
			}{{"1", 1}, {" 7\n", 7}, {"+8", 8}, {"1441", 1441}} {
				if got := parser.parse(tc.raw); got != tc.want {
					t.Errorf("parse(%q) = %d, want %d", tc.raw, got, tc.want)
				}
			}
		})
	}
}

func TestParseConcurrencyEnabled(t *testing.T) {
	for _, tc := range []struct {
		raw         string
		concurrency bool
	}{
		{"", false}, {"true", true}, {"1", false},
		{" true\n", true}, {" 1 ", false}, {"TRUE", false},
		{"false", false}, {"0", false}, {"invalid", false},
	} {
		if got := parseConcurrencyEnabled(tc.raw); got != tc.concurrency {
			t.Errorf("concurrency(%q) = %v, want %v", tc.raw, got, tc.concurrency)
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
