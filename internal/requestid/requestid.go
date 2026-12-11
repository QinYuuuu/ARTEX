// Package requestid validates client-supplied request identifiers shared by
// task intents and side questions.
package requestid

// Valid reports whether id is 1-128 characters of letters, digits, '-', '_',
// '.' or ':'.
func Valid(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == ':' {
			continue
		}
		return false
	}
	return true
}
