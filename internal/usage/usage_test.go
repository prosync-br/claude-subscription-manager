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
	name, got, ok := SoonestReset(c, 95, now)
	if !ok || name != "b" || !got.Equal(mustTime("2026-11-06T14:00:00Z")) {
		t.Fatalf("got %v %v %v", name, got, ok)
	}
}

func weekly(name string, pct float64, reset string) Candidate {
	w := Window{Pct: pct}
	if reset != "" {
		w.ResetsAt = mustTime(reset)
	}
	return Candidate{Name: name, Usage: Usage{Known: true, SevenDay: w}}
}

func rankNames(c []Candidate, now time.Time) []string {
	var out []string
	for _, x := range Rank(c, now) {
		out = append(out, x.Name)
	}
	return out
}

func TestRankPrefersSoonestWeeklyResetEvenWithMoreUsage(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		weekly("longe", 5, "2026-11-12T12:00:00Z"),
		weekly("perto", 60, "2026-11-07T12:00:00Z"),
	}
	if got, want := rankNames(c, now), []string{"perto", "longe"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestRankBreaksWeeklyTieByLowerUsage(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		weekly("alta", 60, "2026-11-07T12:00:00Z"),
		weekly("baixa", 10, "2026-11-07T12:00:00Z"),
	}
	if got, want := rankNames(c, now), []string{"baixa", "alta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestRankPutsAccountsWithoutWeeklyDeadlineLast(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		weekly("resetada", 0, "2026-11-05T12:00:00Z"),
		weekly("semdata", 0, ""),
		{Name: "desconhecida"},
		weekly("vence", 70, "2026-11-10T12:00:00Z"),
	}
	want := []string{"vence", "resetada", "semdata", "desconhecida"}
	if got := rankNames(c, now); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestNextSkipsSoonestWhenAtLimit(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	blocked := weekly("perto", 10, "2026-11-07T12:00:00Z")
	blocked.Usage.FiveHour = Window{Pct: 99, ResetsAt: mustTime("2026-11-06T15:00:00Z")}
	c := []Candidate{blocked, weekly("longe", 50, "2026-11-12T12:00:00Z")}
	n, ok := Next(c, "", 95, now)
	if !ok || n.Name != "longe" {
		t.Fatalf("got %v %v", n.Name, ok)
	}
}

// both is an account with a 5h and a weekly window ("" = no weekly date).
func both(name string, five, seven float64, weeklyReset string) Candidate {
	c := weekly(name, seven, weeklyReset)
	c.Usage.FiveHour = Window{Pct: five}
	return c
}

func balanceNames(c []Candidate, exclude []string, max float64, now time.Time) []string {
	var out []string
	for _, x := range Balance(c, exclude, max, now) {
		out = append(out, x.Name)
	}
	return out
}

func TestBalanceFavorsTokensAboutToExpire(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		both("longe", 0, 20, "2026-11-12T12:00:00Z"), // 80% left in 144h ≈ 0.56/h
		both("perto", 0, 50, "2026-11-07T12:00:00Z"), // 50% left in 24h ≈ 2.08/h
	}
	if got := balanceNames(c, nil, 95, now); !reflect.DeepEqual(got, []string{"perto", "longe"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBalanceFullFiveHourWindowLowersScore(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		both("longe", 0, 20, "2026-11-12T12:00:00Z"),  // 0.56
		both("perto", 90, 50, "2026-11-07T12:00:00Z"), // 2.08 * 0.1 ≈ 0.21
	}
	if got := balanceNames(c, nil, 95, now); !reflect.DeepEqual(got, []string{"longe", "perto"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBalanceSkipsFullExcludedAndUnknown(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		both("cheia", 96, 10, "2026-11-07T12:00:00Z"),
		both("fora", 0, 10, "2026-11-07T12:00:00Z"),
		{Name: "semdado"},
		both("ok", 0, 10, "2026-11-12T12:00:00Z"),
	}
	if got := balanceNames(c, []string{"fora"}, 95, now); !reflect.DeepEqual(got, []string{"ok"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBalanceWithoutWeeklyDateCountsAWeek(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		both("semdata", 0, 0, ""),                      // 100% over 168h ≈ 0.595
		both("comdata", 0, 10, "2026-11-12T12:00:00Z"), // 90% over 144h = 0.625
	}
	if got := balanceNames(c, nil, 95, now); !reflect.DeepEqual(got, []string{"comdata", "semdata"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBalanceTieKeepsInputOrder(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{both("a", 0, 0, ""), both("b", 0, 0, "")}
	if got := balanceNames(c, nil, 95, now); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("got %v", got)
	}
}

func TestParseAccountAndPlan(t *testing.T) {
	cache := `"cachedUsageUtilization":{"fetchedAtMs":1793987376862,"accountUuid":"acc-1","utilization":{"five_hour":{"utilization":4}}}`
	cases := []struct {
		name, in     string
		known, inact bool
		account      string
	}{
		{"paid", `{"oauthAccount":{"accountUuid":"acc-1","billingType":"stripe_subscription","organizationType":"claude_pro"},` + cache + `}`, true, false, "acc-1"},
		{"lapsed", `{"oauthAccount":{"accountUuid":"acc-1","billingType":"none","organizationType":"claude_pro"},` + cache + `}`, true, true, "acc-1"},
		{"team seat", `{"oauthAccount":{"accountUuid":"acc-1","billingType":"none","organizationType":"claude_team"},` + cache + `}`, true, false, "acc-1"},
		{"cache from other account", `{"oauthAccount":{"accountUuid":"acc-2","billingType":"none"},` + cache + `}`, false, true, "acc-2"},
		{"no cache", `{"oauthAccount":{"accountUuid":"acc-3"}}`, false, false, "acc-3"},
	}
	for _, c := range cases {
		u := Parse([]byte(c.in))
		if u.Known != c.known || u.Inactive != c.inact || u.Account != c.account {
			t.Errorf("%s: got %+v", c.name, u)
		}
	}
}
