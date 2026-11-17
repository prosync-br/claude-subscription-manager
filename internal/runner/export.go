package runner

import (
	"time"

	"claude-subscription-manager/internal/usage"
)

// What csm delegar reuses from run's account handling.

// HookSettings is the --settings value that makes Claude write each turn's
// end to marker.
func HookSettings(marker string) (string, error) { return hookSettings(marker) }

// LimitHit reports whether marker holds a turn that ended on the usage limit.
func LimitHit(marker string) bool {
	ev, ok := readMarker(marker)
	return ok && ev.limited()
}

func (r Runner) Env(name string) []string            { return r.env(name) }
func (r Runner) Pool(first string) []usage.Candidate { return r.pool(first) }
func (r Runner) CarryTrust(from, to string)          { r.carryTrust(from, to) }
func (r Runner) RefreshStale()                       { r.refreshStale() }
func (r Runner) NoAccountMsg(pool []usage.Candidate, now time.Time) string {
	return r.noAccountMsg(pool, now)
}
