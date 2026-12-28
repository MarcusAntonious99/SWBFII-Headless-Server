package server

import (
	"math"
	"math/bits"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"swbf2server/internal/sim"
	"swbf2server/internal/store"
)

func gap(points []float64, first []bool) (float64, int) {
	var sum, n [2]float64
	for i, p := range points {
		side := 0
		if first[i] {
			side = 1
		}
		sum[side] += p
		n[side]++
	}
	return math.Abs(sum[0]/n[0] - sum[1]/n[1]), int(math.Abs(n[0] - n[1]))
}

func TestDivide(t *testing.T) {
	for n := 2; n <= 11; n++ {
		for range 20 {
			points := make([]float64, n)
			for i := range points {
				points[i] = float64(rand.IntN(200) - 20)
			}
			best := math.Inf(1)
			for m := range uint(1) << n {
				if bits.OnesCount(m) == n/2 {
					in := make([]bool, n)
					for i := range in {
						in[i] = m>>i&1 == 1
					}
					g, _ := gap(points, in)
					best = min(best, g)
				}
			}
			// The rounding to thousandths may cost a little.
			if g, d := gap(points, divide(points)); d != n%2 || g > best+0.5 {
				t.Fatalf("%v: gap %.2f, best %.2f, sizes differ by %d", points, g, best, d)
			}
		}
	}
	points := make([]float64, 64)
	for i := range points {
		points[i] = rand.Float64() * 300
	}
	start := time.Now()
	if g, d := gap(points, divide(points)); d != 0 || g > 0.5 {
		t.Fatal(g, d)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatal("too slow for the time between maps: ", d)
	}
	if g, d := gap([]float64{0, 0, 0}, divide([]float64{0, 0, 0})); g != 0 || d != 1 {
		t.Fatal("no points at all")
	}
}

func TestBalanceBetweenMaps(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	set := r.Settings()
	set.AutoAssign, set.BalanceTeams = true, true
	r.ok(r.SaveSettings(set))
	r.ok(r.Restart())
	r.g = <-r.games
	r.waitState(Running)
	// Good and Better must be split up, and so must the two others.
	for name, score := range map[string]int{"Good": 100, "Better": 110, "Bad": 10} {
		r.ok(r.st.SaveMatch(store.Match{Map: "x", Players: []store.MatchPlayer{{Hash: sim.Hash(name), Name: name, Score: score}}}))
		r.g.Join(name, sim.Hash(name), "Rep")
	}
	r.g.Join("New", sim.Hash("New"), "Rep")
	r.tick()
	team := func() map[string]string {
		m := map[string]string{}
		for _, p := range r.g.Players() {
			m[p.Name] = p.Team
		}
		return m
	}
	if m := team(); m["Good"] != "Rep" || m["Better"] != "Rep" {
		t.Fatal("moved during the match")
	}
	r.g.EndMatch()
	r.waitMap("geo1c_con")
	if m := team(); m["Good"] == m["Better"] || m["Bad"] == m["New"] {
		t.Fatal(m)
	}
	if !slices.Contains([]string{"Rep", "CIS"}, team()["New"]) {
		t.Fatal(team())
	}
}
