// Package errors defines transport-independent application error categories.
package errors

type Kind uint8

const (
	Invalid Kind = iota
	NotFound
	Conflict
	Unavailable
	RateLimited
	Upstream
	Unauthorized
	Forbidden
	Gone
	Unprocessable
)

// Error retains the existing user-facing message while classifying the failure.
type Error struct {
	Kind    Kind
	Message string
}

func (e *Error) Error() string            { return e.Message }
func New(kind Kind, message string) error { return &Error{Kind: kind, Message: message} }
