package server

import (
	"fmt"
	"log"
	"math"
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"

	"swbf2server/internal/rcon"
)

// balance divides the players for the next map (GAM-5). The game itself puts
// everybody on a side again at every map, when they have finished loading, so
// this has to reach the plugin within a few seconds of the match's end. It
// doesn't touch the match being played.
func (s *Server) balance(rc *rcon.Client, players []rcon.Player) error {
	points := make([]float64, len(players))
	known := make([]bool, len(players))
	sum, n := 0.0, 0
	for i, p := range players {
		if !usableID(p, players) {
			continue
		}
		avg, ok, err := s.st.AverageScore(p.Hash)
		if err != nil {
			return err
		}
		if points[i], known[i] = avg, ok; ok {
			sum += avg
			n++
		}
	}
	for i := range points {
		if !known[i] && n > 0 {
			points[i] = sum / float64(n) // new here: as good as the others on average
		}
	}
	sides := [2]string{"-", "-"}
	if len(players) > 1 {
		first := divide(points)
		var slots [2][]string
		var total [2]float64
		for i, p := range players {
			side := 1
			if first[i] {
				side = 0
			}
			slots[side] = append(slots[side], strconv.Itoa(p.Slot))
			total[side] += points[i]
		}
		for i := range sides {
			sides[i] = strings.Join(slots[i], ",")
			total[i] /= float64(len(slots[i]))
		}
		log.Printf("teams for the next map: %d players averaging %.1f points against %d averaging %.1f",
			len(slots[0]), total[0], len(slots[1]), total[1])
	}
	_, err := rc.Command(fmt.Sprintf("sides %s %s", sides[0], sides[1]))
	return err
}

// divide splits players into two groups whose sizes differ by at most one and
// whose averages are as close as possible, and says who is in the first. Which
// group comes first, and which of several equally good splits it is, is chance.
func divide(points []float64) []bool {
	n := len(points)
	k := n / 2
	order := rand.Perm(n)
	low, high := math.Inf(1), math.Inf(-1)
	for _, p := range points {
		low, high = min(low, p), max(high, p)
	}
	// Whole numbers from 0 to 1000 make it possible to look at all sums.
	weight := make([]uint, n)
	total := 0
	for i, j := range order {
		if high > low {
			weight[i] = uint(math.Round((points[j] - low) / (high - low) * 1000))
		}
		total += int(weight[i])
	}
	// reach[i][c] has bit x set if c of the first i players can add up to x.
	reach := make([][]*big.Int, n+1)
	reach[0] = make([]*big.Int, k+1)
	for c := range reach[0] {
		reach[0][c] = new(big.Int)
	}
	reach[0][0].SetBit(reach[0][0], 0, 1)
	for i, w := range weight {
		reach[i+1] = make([]*big.Int, k+1)
		reach[i+1][0] = reach[i][0]
		for c := 1; c <= k; c++ {
			with := new(big.Int).Lsh(reach[i][c-1], w)
			reach[i+1][c] = with.Or(with, reach[i][c])
		}
	}
	best, sum := math.Inf(1), 0
	for x := 0; x <= total; x++ {
		if reach[n][k].Bit(x) == 1 {
			if d := math.Abs(float64(x)/float64(k) - float64(total-x)/float64(n-k)); d < best {
				best, sum = d, x
			}
		}
	}
	flip := rand.IntN(2) == 0
	in := make([]bool, n)
	for i, c := n, k; i > 0; i-- {
		chosen := false
		if w := int(weight[i-1]); reach[i-1][c].Bit(sum) == 0 {
			chosen, c, sum = true, c-1, sum-w
		}
		in[order[i-1]] = chosen != flip
	}
	return in
}
