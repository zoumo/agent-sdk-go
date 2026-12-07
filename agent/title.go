package agent

import "context"

// TitleSetter is an optional Session capability that sets the native display
// title of the current attachment. Title must be valid UTF-8 with at least one
// non-whitespace character and no NUL. Success acknowledges the native request
// and does not establish the observed title. An unknown outcome must not be retried.
type TitleSetter interface {
	SetTitle(ctx context.Context, title string) error
}
