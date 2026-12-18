package state

import (
	"fmt"
	"strings"
)

// validStatuses enumerates every status an upload record can hold.
var validStatuses = map[Status]bool{
	StatusOK:            true,
	StatusSkippedSame:   true,
	StatusSkippedExists: true,
	StatusOverwritten:   true,
	StatusFailed:        true,
}

// Valid reports whether s is a status the database can store.
func (s Status) Valid() bool { return validStatuses[s] }

// statusNames renders the accepted statuses for error messages.
func statusNames() string {
	return "ok|skipped_same|skipped_exists|overwritten|failed"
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
