package usage

import (
	"reflect"
	"testing"
	"time"
)

const sample = `{"other":1,"cachedUsageUtilization":{"fetchedAtMs":1793987376862,"accountUuid":"x","utilization":{"five_hour":{"utilization":4,"resets_at":"2026-11-06T19:39:59.681197+00:00"},"seven_day":{"utilization":40,"resets_at":"2026-11-09T21:59:59.681224+00:00"},"extra_usage":{"is_enabled":false}}}}`

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseRealShape(t *testing.T) {
	u := Parse([]byte(sample))
	if !u.Known || u.FiveHour.Pct != 4 || u.SevenDay.Pct != 40 {
		t.Fatalf("%+v", u)
	}
	if !u.FiveHour.ResetsAt.Equal(mustTime("2026-11-06T19:39:59.681197Z")) {
		t.Fatalf("reset %v", u.FiveHour.ResetsAt)
	}
	if u.FetchedAt.UnixMilli() != 1793987376862 {
		t.Fatalf("fetched %v", u.FetchedAt)
	}
}

func TestParseUnknown(t *testing.T) {
	for _, in := range []string{``, `{}`, `not json`, `{"cachedUsageUtilization":{"utilization":{}}}`, `{"cachedUsageUtilization":null}`} {
		if Parse([]byte(in)).Known {
			t.Errorf("%q should be unknown", in)
		}
	}
}

func TestEffective(t *testing.T) {
	u := Parse([]byte(sample))
	if got := u.Effective(mustTime("2026-11-06T12:00:00Z")); got != 40 {
		t.Fatalf("got %v", got)
	}
	if got := u.Effective(mustTime("2026-11-10T00:00:00Z")); got != 0 {
		t.Fatalf("after resets got %v", got)
	}
	if (Usage{}).Effective(time.Now()) != -1 {
		t.Fatal("unknown must be -1")
	}
}

func mk(name string, pct float64, reset string) Candidate {
	return Candidate{Name: name, Usage: Usage{Known: true, FiveHour: Window{Pct: pct, ResetsAt: mustTime(reset)}}}
}

func TestRankAndNext(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		mk("principal", 97, "2026-11-06T15:00:00Z"),
		{Name: "semdado"},
		mk("conta2", 12, "2026-11-06T18:00:00Z"),
		mk("conta3", 12, "2026-11-06T18:00:00Z"),
	}
	r := Rank(c, now)
	names := []string{r[0].Name, r[1].Name, r[2].Name, r[3].Name}
	if want := []string{"conta2", "conta3", "principal", "semdado"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("got %v", names)
	}
	n, ok := Next(c, "principal", 95, now)
	if !ok || n.Name != "conta2" {
		t.Fatalf("got %v %v", n.Name, ok)
	}
	if _, ok := Next([]Candidate{c[0], c[1]}, "principal", 95, now); ok {
		t.Fatal("no candidate expected")
	}
}

func TestSoonestReset(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{mk("a", 99, "2026-11-06T15:00:00Z"), mk("b", 100, "2026-11-06T14:00:00Z"), {Name: "x"}}
	got, ok := SoonestReset(c, 95, now)
	if !ok || !got.Equal(mustTime("2026-11-06T14:00:00Z")) {
		t.Fatalf("got %v %v", got, ok)
	}
}
