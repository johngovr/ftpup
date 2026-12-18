package notify

import (
	"context"
	"errors"

	"github.com/johngovr/ftpup/internal/state"
)

// ErrUnavailable marks a transient "notification service is not ready"
// failure. The agent keeps the event pending and retries with backoff instead
// of counting it against the display attempt limit.
var ErrUnavailable = errors.New("notification service unavailable")

// Displayer shows one notification event. Implementations are platform
// specific.
type Displayer interface {
	Display(ctx context.Context, n state.Notification) error
}
