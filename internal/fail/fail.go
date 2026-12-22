// Package fail defines the errors that cross package boundaries. Anything
// else is an internal error: it is logged, and users see a generic message.
package fail

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrForbidden = errors.New("you do not have permission to do that")
	// ErrReauth means the action needs a recent passkey check.
	ErrReauth = errors.New("confirm it is you with your passkey first")
	// ErrBusy means the server is at a limit and the caller may retry.
	ErrBusy = errors.New("the server is busy, try again soon")
)

// Invalid is a mistake in user input. Its message is safe to show.
type Invalid string

func (e Invalid) Error() string { return string(e) }

func Invalidf(format string, a ...any) error { return Invalid(fmt.Sprintf(format, a...)) }
