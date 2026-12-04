package github

import "time"

// SetCallerClock sets the clock of f's repository cache; f must have a caller
// identity.
func SetCallerClock(f *Forge, now func() time.Time) {
	f.callers.now = now
}
