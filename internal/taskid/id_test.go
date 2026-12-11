package taskid

import "testing"

func TestCanonical(t *testing.T) {
	for raw, want := range map[string]string{"42": "42", "00042": "42", "+42": "42"} {
		if got, ok := Canonical(raw); !ok || got != want {
			t.Fatalf("Canonical(%q)=(%q,%v), want (%q,true)", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "0", "-1", "abc", "42x"} {
		if got, ok := Canonical(raw); ok {
			t.Fatalf("Canonical(%q)=(%q,true), want invalid", raw, got)
		}
	}
}
