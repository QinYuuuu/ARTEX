package settings

import "testing"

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
