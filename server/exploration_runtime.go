package server

import "github.com/Autumn-27/artex/internal/explorationruntime"

// explorationChat borrows the model runtime's live readiness check. It resolves
// the model lazily because the exploration binding is published before the
// model execution resources are attached to the Runtime.
type explorationChat struct{ s *Runtime }

func (c explorationChat) Available(key string) bool { return c.s.agents.ChatAvailable(key) }

func (c explorationChat) UnavailableReason() string { return c.s.agents.ChatUnavailableReason() }

var _ explorationruntime.ChatAvailability = explorationChat{}
