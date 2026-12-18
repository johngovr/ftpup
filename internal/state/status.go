package state

import (
	"fmt"
	"strings"
)

// statuses lists every status an upload record can hold, in the order rendered
// by statusNames. It is the single source of truth for both the validity set
// and the names shown in error messages.
var statuses = []Status{
	StatusOK,
	StatusSkippedSame,
	StatusSkippedExists,
	StatusOverwritten,
	StatusFailed,
}

// validStatuses is the lookup set derived from statuses.
var validStatuses = func() map[Status]bool {
	m := make(map[Status]bool, len(statuses))
	for _, s := range statuses {
		m[s] = true
	}
	return m
}()

// Valid reports whether s is a status the database can store.
func (s Status) Valid() bool { return validStatuses[s] }

// statusNames renders the accepted statuses for error messages.
func statusNames() string {
	names := make([]string, len(statuses))
	for i, s := range statuses {
		names[i] = string(s)
	}
	return strings.Join(names, "|")
}

// ParseStatuses parses status names as accepted by the history command and the
// panel API: each element may itself be a comma-separated list. Blank entries
// are ignored.
func ParseStatuses(raw []string) ([]Status, error) {
	var out []Status
	for _, v := range raw {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			st := Status(part)
			if !st.Valid() {
				return nil, fmt.Errorf("invalid status %q (%s)", part, statusNames())
			}
			out = append(out, st)
		}
	}
	return out, nil
}
