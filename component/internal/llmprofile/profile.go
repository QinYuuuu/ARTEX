// Package llmprofile checks persisted model profiles before binding them.
package llmprofile

import (
	"strings"

	"github.com/Autumn-27/artex/db"
)

// Reader is the profile lookup shared by the LLM and Agent stores.
type Reader interface {
	ProfileByID(int64) (*db.LLMProfile, error)
}

// Ready checks the saved key without constructing a provider or testing connectivity.
func Ready(store Reader, id int64) bool {
	if store == nil {
		return false
	}
	profile, err := store.ProfileByID(id)
	return err == nil && profile != nil && strings.TrimSpace(profile.APIKey) != ""
}
