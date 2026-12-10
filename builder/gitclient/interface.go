// Package gitclient runs Git commands with isolated configuration and HTTP(S)
// authentication, without persisting credentials or exposing Git diagnostics.
package gitclient

import "context"

// Client is safe for concurrent use against independent working directories.
// Callers own repository lifetimes and select the commands to execute.
type Client interface {
	// ValidateRemoteURL checks the supported transport and credential format.
	ValidateRemoteURL(raw string) error
	// Run executes trusted Git arguments in dir (empty uses the current directory).
	// Credentials embedded in remoteURL take precedence over tokenEnv. tokenEnv is
	// the name of an environment variable containing a bearer token, not the token.
	// Exact remoteURL arguments are replaced with a credential-free URL.
	Run(ctx context.Context, remoteURL, tokenEnv, dir string, args ...string) (string, error)
}
