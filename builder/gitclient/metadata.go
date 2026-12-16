package gitclient

import (
	"net/url"
	"regexp"
)

var commitPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func ValidCommit(value string) bool { return commitPattern.MatchString(value) }

// PublicURL is safe for API responses and persisted snapshot provenance. Never
// return the original input on parse failure: it may contain a credential.
func PublicURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}
