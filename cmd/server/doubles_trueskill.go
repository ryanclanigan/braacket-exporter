package main

import "math"

type doublesRating struct{ mean, variance float64 }

// Use the same no-draw Gaussian update for a 2v2 match and for two independent pairs.
func rateDoubles(sides ...*doublesRating) {
	const beta = 25.0 / 6
	const tau = 25.0 / 300
	total := float64(len(sides)) * beta * beta
	diff := 0.0
	for i, p := range sides {
		if p.variance == 0 {
			p.mean = 25
			p.variance = 625.0 / 9
		}
		p.variance += tau * tau
		total += p.variance
		if i < len(sides)/2 {
			diff += p.mean
		} else {
			diff -= p.mean
		}
	}
	scale := math.Sqrt(total)
	t := diff / scale
	v := math.Exp(-t*t/2) / math.Sqrt(2*math.Pi) / (.5 * math.Erfc(-t/math.Sqrt2))
	w := v * (v + t)
	for i, p := range sides {
		gain := p.variance / scale
		if i >= len(sides)/2 {
			gain = -gain
		}
		p.mean += gain * v
		p.variance = math.Max(1e-9, p.variance-gain*gain*w)
	}
}

// Partnership treats each pair as a competitor. Team skill combines the two
// doubles players' independent estimates, including all their other partners.
func addDoublesTrueSkill(board *doublesBoard, sets []doublesResult) {
	players := map[string]*doublesRating{}
	pairs := map[doublesPair]*doublesRating{}
	for _, set := range sets {
		a, b := set.winner, set.loser
		for _, side := range []doublesPair{a, b} {
			if pairs[side] == nil {
				pairs[side] = &doublesRating{}
			}
			for _, id := range side {
				if players[id] == nil {
					players[id] = &doublesRating{}
				}
			}
		}
		rateDoubles(players[a[0]], players[a[1]], players[b[0]], players[b[1]])
		rateDoubles(pairs[a], pairs[b])
	}
	for _, player := range board.Individuals {
		rating := players[player.ID]
		player.Skill = rating.mean - 3*math.Sqrt(rating.variance)
	}
	for _, team := range board.Teams {
		x, y, p := players[team.IDs[0]], players[team.IDs[1]], pairs[team.IDs]
		team.Skill = x.mean + y.mean - 3*math.Sqrt(x.variance+y.variance)
		team.Partnership = p.mean - 3*math.Sqrt(p.variance)
	}
}
