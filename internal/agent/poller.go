// Package agent orchestrates the desktop agent: it polls notification events,
// displays them, and hosts the read-only web panel in the user session.
package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/johngovr/ftpup/internal/notify"
	"github.com/johngovr/ftpup/internal/state"
)

const (
	// DefaultPollInterval is how often the agent looks for new events.
	DefaultPollInterval = time.Second
	// MaxEventsPerPoll bounds one poll's work.
	MaxEventsPerPoll = 50
	// maxDisplayAttempts is the number of failed displays before an event is
	// dropped instead of retried forever.
	maxDisplayAttempts = 3
	// displayedRetention and createdRetention drive event cleanup.
	displayedRetention = 24 * time.Hour
	createdRetention   = 7 * 24 * time.Hour
	pruneInterval      = time.Hour
	// Unavailable errors (for example the desktop notification service has
	// not started yet at login) are retried with exponential backoff and do
	// not consume the display attempt budget.
	initialUnavailableBackoff = 2 * time.Second
	maxUnavailableBackoff     = time.Minute
)

// Logger is the subset of logging.Logger used by the agent.
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// Poller polls notification events and hands them to a Displayer.
type Poller struct {
	store       *state.Store
	display     notify.Displayer
	log         Logger
	minInterval time.Duration
	poll        time.Duration
	now         func() time.Time
	lastPrune   time.Time

	unavailableBackoff time.Duration
	unavailableUntil   time.Time
}

// NewPoller builds a poller. minInterval is the collapse window for file
// notifications.
func NewPoller(store *state.Store, display notify.Displayer, log Logger, minInterval time.Duration) *Poller {
	if minInterval < 0 {
		minInterval = 0
	}
	return &Poller{
		store:       store,
		display:     display,
		log:         log,
		minInterval: minInterval,
		poll:        DefaultPollInterval,
		now:         time.Now,
	}
}

// SetNow replaces the clock (tests only).
func (a *Poller) SetNow(now func() time.Time) { a.now = now }

// SetPollInterval replaces the poll interval (tests only).
func (a *Poller) SetPollInterval(d time.Duration) { a.poll = d }

// Run polls until ctx is cancelled.
func (a *Poller) Run(ctx context.Context) error {
	a.log.Infof("notification poller started (poll=%s min_interval=%s)", a.poll, a.minInterval)
	a.maybePrune()
	a.pollOnce(ctx)

	ticker := time.NewTicker(a.poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			a.log.Infof("notification poller stopped")
			return nil
		case <-ticker.C:
			a.pollOnce(ctx)
		}
	}
}

// PollOnce runs one poll cycle. Exposed for tests.
func (a *Poller) PollOnce(ctx context.Context) { a.pollOnce(ctx) }

func (a *Poller) pollOnce(ctx context.Context) {
	a.maybePrune()
	if a.now().Before(a.unavailableUntil) {
		return
	}
	events, err := a.store.UndisplayedNotifications(MaxEventsPerPoll)
	if err != nil {
		a.log.Warnf("load notification events: %v", err)
		return
	}
	for _, group := range groupEvents(events, a.minInterval) {
		if ctx.Err() != nil {
			return
		}
		if err := a.show(ctx, group); err != nil {
			if errors.Is(err, notify.ErrUnavailable) {
				a.deferUnavailable(err)
				return
			}
			a.log.Warnf("display notification: %v", err)
			a.noteFailure(group)
			continue
		}
		a.clearUnavailable()
		for _, e := range group {
			if err := a.store.MarkNotificationDisplayed(e.ID); err != nil {
				a.log.Warnf("mark notification %d displayed: %v", e.ID, err)
			}
		}
	}
}

func (a *Poller) deferUnavailable(err error) {
	first := a.unavailableBackoff == 0
	if first {
		a.unavailableBackoff = initialUnavailableBackoff
		a.log.Warnf("notification service unavailable; will retry with backoff: %v", err)
	} else {
		a.unavailableBackoff *= 2
		if a.unavailableBackoff > maxUnavailableBackoff {
			a.unavailableBackoff = maxUnavailableBackoff
		}
		a.log.Debugf("notification service still unavailable; next retry in %s: %v",
			a.unavailableBackoff, err)
	}
	a.unavailableUntil = a.now().Add(a.unavailableBackoff)
}

func (a *Poller) clearUnavailable() {
	if a.unavailableBackoff == 0 {
		return
	}
	a.log.Infof("notification service available; resuming delivery")
	a.unavailableBackoff = 0
	a.unavailableUntil = time.Time{}
}

func (a *Poller) show(ctx context.Context, group []state.Notification) error {
	if len(group) == 1 {
		return a.display.Display(ctx, group[0])
	}
	a.log.Debugf("collapsing %d file notifications", len(group))
	return a.display.Display(ctx, notify.NewSummaryEvent(group, a.now()))
}

func (a *Poller) noteFailure(group []state.Notification) {
	for _, e := range group {
		attempts, err := a.store.NoteNotificationAttempt(e.ID)
		if err != nil {
			a.log.Warnf("note notification %d attempt: %v", e.ID, err)
			continue
		}
		if attempts >= maxDisplayAttempts {
			a.log.Warnf("giving up on notification %d after %d attempts", e.ID, attempts)
			if err := a.store.MarkNotificationDisplayed(e.ID); err != nil {
				a.log.Warnf("mark notification %d displayed: %v", e.ID, err)
			}
		}
	}
}

func (a *Poller) maybePrune() {
	now := a.now()
	if !a.lastPrune.IsZero() && now.Sub(a.lastPrune) < pruneInterval {
		return
	}
	a.lastPrune = now
	n, err := a.store.PruneNotifications(
		now.Add(-displayedRetention), now.Add(-createdRetention))
	if err != nil {
		a.log.Warnf("prune notifications: %v", err)
		return
	}
	if n > 0 {
		a.log.Debugf("pruned %d notification events", n)
	}
}

// groupEvents merges consecutive informational file events created within
// minInterval of the group's first event. Failures and batch events are always
// their own group.
func groupEvents(events []state.Notification, minInterval time.Duration) [][]state.Notification {
	var groups [][]state.Notification
	for _, e := range events {
		if len(groups) > 0 && canMerge(groups[len(groups)-1], e, minInterval) {
			groups[len(groups)-1] = append(groups[len(groups)-1], e)
			continue
		}
		groups = append(groups, []state.Notification{e})
	}
	return groups
}

func canMerge(group []state.Notification, e state.Notification, minInterval time.Duration) bool {
	if e.Kind != state.NotificationFile || e.Severity != state.SeverityInfo {
		return false
	}
	first := group[0]
	if first.Kind != state.NotificationFile || first.Severity != state.SeverityInfo {
		return false
	}
	return e.CreatedAt.Sub(first.CreatedAt) <= minInterval
}

func (a *Poller) String() string {
	return fmt.Sprintf("agent.Poller(min_interval=%s)", a.minInterval)
}
