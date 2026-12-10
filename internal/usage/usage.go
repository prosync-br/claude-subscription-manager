// Package usage reads the usage cache Claude Code keeps in .claude.json
// (key cachedUsageUtilization; internal and undocumented, so every failure
// degrades to "unknown" instead of an error).
package usage

import (
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

type Window struct {
	Pct      float64
	ResetsAt time.Time
}

type Usage struct {
	Known     bool
	FiveHour  Window
	SevenDay  Window
	FetchedAt time.Time
	// Account is the logged-in account (oauthAccount.accountUuid), "" if
	// unknown. Two profiles with the same Account share one usage limit.
	Account string
	// Inactive: Claude Code reports no paid plan for the logged-in account
	// (billingType "none", e.g. a lapsed Pro or a free account).
	Inactive bool
}

type rawWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at"`
}

type rawFile struct {
	OAuth *struct {
		AccountUUID string `json:"accountUuid"`
		BillingType string `json:"billingType"`
		OrgType     string `json:"organizationType"`
	} `json:"oauthAccount"`
	Cached *struct {
		FetchedAtMs int64  `json:"fetchedAtMs"`
		AccountUUID string `json:"accountUuid"`
		Utilization struct {
			FiveHour *rawWindow `json:"five_hour"`
			SevenDay *rawWindow `json:"seven_day"`
		} `json:"utilization"`
	} `json:"cachedUsageUtilization"`
}

func Read(path string) Usage {
	b, err := os.ReadFile(path)
	if err != nil {
		return Usage{}
	}
	return Parse(b)
}

func Parse(b []byte) Usage {
	var f rawFile
	if json.Unmarshal(b, &f) != nil {
		return Usage{}
	}
	var u Usage
	if f.OAuth != nil {
		u.Account = f.OAuth.AccountUUID
		u.Inactive = inactive(f.OAuth.BillingType, f.OAuth.OrgType)
	}
	// A cache left by another account (after a /login) is not this account's.
	if f.Cached == nil || (u.Account != "" && f.Cached.AccountUUID != "" && f.Cached.AccountUUID != u.Account) {
		return u
	}
	fh, ok1 := toWindow(f.Cached.Utilization.FiveHour)
	sd, ok2 := toWindow(f.Cached.Utilization.SevenDay)
	if !ok1 && !ok2 {
		return u
	}
	u.Known, u.FiveHour, u.SevenDay, u.FetchedAt = true, fh, sd, time.UnixMilli(f.Cached.FetchedAtMs)
	return u
}

// inactive: billingType "none" means no paid plan, for personal plans only;
// team and enterprise seats are billed to the organization, so they never
// count as inactive.
func inactive(billing, org string) bool {
	return billing == "none" && !strings.Contains(org, "team") && !strings.Contains(org, "enterprise")
}

func toWindow(w *rawWindow) (Window, bool) {
	if w == nil || w.Utilization == nil {
		return Window{}, false
	}
	out := Window{Pct: *w.Utilization}
	if t, err := time.Parse(time.RFC3339Nano, w.ResetsAt); err == nil {
		out.ResetsAt = t
	}
	return out, true
}

// At is the window's usage at time now; a window whose reset passed is 0.
func (w Window) At(now time.Time) float64 {
	if !w.ResetsAt.IsZero() && now.After(w.ResetsAt) {
		return 0
	}
	return w.Pct
}

// Effective is the higher of both windows at now, or -1 when unknown.
func (u Usage) Effective(now time.Time) float64 {
	if !u.Known {
		return -1
	}
	a, b := u.FiveHour.At(now), u.SevenDay.At(now)
	if a > b {
		return a
	}
	return b
}

type Candidate struct {
	Name  string
	Usage Usage
}

// weeklyDeadline is when the account's current weekly tokens expire; false
// when no date is known or the week already reset (nothing about to expire).
func (u Usage) weeklyDeadline(now time.Time) (time.Time, bool) {
	t := u.SevenDay.ResetsAt
	return t, !t.IsZero() && t.After(now)
}

// Rank orders accounts so tokens about to expire get spent first: soonest
// weekly reset, then lower usage. Accounts with no weekly deadline come after
// those with one, unknown usage last; ties keep input order.
func Rank(c []Candidate, now time.Time) []Candidate {
	out := append([]Candidate(nil), c...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Usage, out[j].Usage
		if a.Known != b.Known {
			return a.Known
		}
		da, oka := a.weeklyDeadline(now)
		db, okb := b.weeklyDeadline(now)
		if oka != okb {
			return oka
		}
		if oka && !da.Equal(db) {
			return da.Before(db)
		}
		return a.Effective(now) < b.Effective(now)
	})
	return out
}

// Next is the best known candidate other than current below threshold.
func Next(c []Candidate, current string, threshold float64, now time.Time) (Candidate, bool) {
	for _, cand := range Rank(c, now) {
		if cand.Name == current || !cand.Usage.Known {
			continue
		}
		if cand.Usage.Effective(now) < threshold {
			return cand, true
		}
	}
	return Candidate{}, false
}

// SoonestReset is which blocked account becomes usable first, and when.
func SoonestReset(c []Candidate, threshold float64, now time.Time) (string, time.Time, bool) {
	var name string
	var best time.Time
	for _, cand := range c {
		if !cand.Usage.Known {
			continue
		}
		var free time.Time
		for _, w := range []Window{cand.Usage.FiveHour, cand.Usage.SevenDay} {
			if w.At(now) >= threshold && w.ResetsAt.After(free) {
				free = w.ResetsAt
			}
		}
		if free.IsZero() {
			continue
		}
		if best.IsZero() || free.Before(best) {
			name, best = cand.Name, free
		}
	}
	return name, best, !best.IsZero()
}

// Score is how urgently the account should take work: weekly percent left per
// hour until the weekly reset (no date → a full week), scaled by the room left
// in the 5h window, so tokens about to expire go first without draining one
// account's window.
func (u Usage) Score(now time.Time) float64 {
	hours := 168.0
	if t, ok := u.weeklyDeadline(now); ok {
		hours = max(1, t.Sub(now).Hours())
	}
	urgency := (100 - u.SevenDay.At(now)) / hours
	room := (100 - u.FiveHour.At(now)) / 100
	return urgency * room
}

// Balance lists the accounts that may take work, highest Score first: known
// usage, below maxPct, not in exclude. Ties go to lower usage, then input order.
func Balance(c []Candidate, exclude []string, maxPct float64, now time.Time) []Candidate {
	var out []Candidate
	for _, cand := range c {
		if !cand.Usage.Known || slices.Contains(exclude, cand.Name) || cand.Usage.Effective(now) >= maxPct {
			continue
		}
		out = append(out, cand)
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := out[i].Usage.Score(now), out[j].Usage.Score(now)
		if si != sj {
			return si > sj
		}
		return out[i].Usage.Effective(now) < out[j].Usage.Effective(now)
	})
	return out
}
