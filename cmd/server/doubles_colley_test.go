package main

import (
	"math"
	"testing"
)

func TestColleyFixedPartnersMatchPartnership(t *testing.T) {
	// 2-0 in a disconnected pool gives 2/3 vs 1/3. The other pool splits 1-1.
	pairs := []colleyRow{{0, 1}, {0, 1}, {2, 3}, {3, 2}}
	players := []colleyRow{{0, 2, 1, 3}, {1, 3, 0, 2}, {4, 6, 5, 7}, {6, 4, 7, 5}}
	for width, sets := range map[int][]colleyRow{1: pairs, 2: players} {
		got, err := solveDoublesColley(4*width, width, sets)
		if err != nil {
			t.Fatal(err)
		}
		for i, rating := range got {
			want := []float64{2.0 / 3, 1.0 / 3, .5, .5}[i/width]
			if math.Abs(rating-want) > 1e-10 {
				t.Fatalf("side size %d, rating %d: got %g want %g", width, i, rating, want)
			}
		}
	}
}

func TestPlayerColleyAcrossTeammates(t *testing.T) {
	// A and B beat C and D. Then A and C beat B and D.
	// A is 2-0, D is 0-2 and the other two players split.
	got, err := solveDoublesColley(4, 2, []colleyRow{{0, 2, 1, 3}, {0, 1, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []float64{.75, .5, .5, .25} {
		if math.Abs(got[i]-want) > 1e-10 {
			t.Fatalf("rating %d: got %g want %g", i, got[i], want)
		}
	}
}
