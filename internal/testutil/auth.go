// Package testutil contains helpers for cross-layer tests.
package testutil

import "github.com/Autumn-27/artex/builder/jwt"

// SignToken builds a token for protocol tests using the application's signer.
func SignToken(key []byte) (string, error) { return jwt.Sign(key) }
