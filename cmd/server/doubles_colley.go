package main

import "errors"

type doublesResult struct{ winner, loser doublesPair }

// Each row is (winner, loser) or (winner, loser, teammate, opponent).
type colleyRow [4]int

func addDoublesColley(board *doublesBoard, sets []doublesResult) error {
	teams := map[doublesPair]int{}
	players := map[string]int{}
	partnership := make([]colleyRow, 0, len(sets))
	individual := make([]colleyRow, 0, len(sets))
	for _, s := range sets {
		w, l := s.winner, s.loser
		for _, side := range []doublesPair{w, l} {
			if _, ok := teams[side]; !ok {
				teams[side] = len(teams)
			}
			for _, id := range side {
				if _, ok := players[id]; !ok {
					players[id] = len(players)
				}
			}
		}
		partnership = append(partnership, colleyRow{teams[w], teams[l]})
		individual = append(individual, colleyRow{players[w[0]], players[l[0]], players[w[1]], players[l[1]]})
	}
	pairs, err := solveDoublesColley(len(teams), 1, partnership)
	if err != nil {
		return err
	}
	ratings, err := solveDoublesColley(len(players), 2, individual)
	if err != nil {
		return err
	}
	for _, t := range board.Teams {
		t.Partnership = pairs[teams[t.IDs]]
		average := (ratings[players[t.IDs[0]]] + ratings[players[t.IDs[1]]]) / 2
		t.Skill = average
	}
	for _, p := range board.Individuals {
		p.Skill = ratings[players[p.ID]]
	}
	return nil
}

// Center ratings on 0.5. Each set contributes +1 for each winner and -1
// for each loser in a row of X. Solve (2I + X'X / sideSize)d = X'1 / 2.
// With one competitor per side this is ordinary Colley. With two, each
// player gets credit relative to the difference between the team averages.
// Partners who always play together reproduce their partnership rating.
func solveDoublesColley(n, sideSize int, sets []colleyRow) ([]float64, error) {
	x := make([]float64, n)
	r := make([]float64, n)
	diag := make([]float64, n)
	for i := range diag {
		diag[i] = 2
	}
	for _, s := range sets {
		for j := 0; j < 2*sideSize; j += 2 {
			r[s[j]] += 0.5
			r[s[j+1]] -= 0.5
			diag[s[j]] += 1 / float64(sideSize)
			diag[s[j+1]] += 1 / float64(sideSize)
		}
	}
	// Diagonally preconditioned conjugate gradients. Applying the matrix
	// directly from set rows avoids a dense matrix for all historical pairs.
	p, ap := make([]float64, n), make([]float64, n)
	var previous float64
	for step := 0; step <= n+32; step++ {
		var norm float64
		for i, v := range r {
			norm += v * v / diag[i]
		}
		if norm < 1e-24 {
			for i := range x {
				x[i] += 0.5
			}
			return x, nil
		}
		beta := 0.0
		if step > 0 {
			beta = norm / previous
		}
		previous = norm
		for i := range p {
			p[i] = r[i]/diag[i] + beta*p[i]
			ap[i] = 2 * p[i]
		}
		for _, s := range sets {
			var gap float64
			for j := 0; j < 2*sideSize; j += 2 {
				gap += p[s[j]] - p[s[j+1]]
			}
			gap /= float64(sideSize)
			for j := 0; j < 2*sideSize; j += 2 {
				ap[s[j]] += gap
				ap[s[j+1]] -= gap
			}
		}
		var denom float64
		for i := range p {
			denom += p[i] * ap[i]
		}
		alpha := norm / denom
		for i := range x {
			x[i] += alpha * p[i]
			r[i] -= alpha * ap[i]
		}
	}
	return nil, errors.New("doubles Colley solver did not converge")
}
