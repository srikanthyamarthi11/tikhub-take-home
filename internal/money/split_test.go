package money

import "testing"

func TestDivideSumsToGross(t *testing.T) {
	// The property that matters: whatever the amount and the percentages, the
	// three legs must add up to exactly what the buyer paid. Anything else
	// means money was invented or lost.
	amounts := []int64{1, 2, 3, 7, 99, 100, 101, 999, 1000, 1234, 99999, 100000003}
	shares := [][2]int{{0, 0}, {1000, 0}, {2000, 500}, {3333, 3333}, {9999, 0}, {1, 1}}

	for _, gross := range amounts {
		for _, sh := range shares {
			s, err := Divide(gross, sh[0], sh[1])
			if err != nil {
				t.Fatalf("Divide(%d, %d, %d) unexpected error: %v", gross, sh[0], sh[1], err)
			}
			if got := s.Total(); got != gross {
				t.Errorf("Divide(%d, %d, %d) legs sum to %d, want %d (split=%+v)",
					gross, sh[0], sh[1], got, gross, s)
			}
			if s.Platform < 0 || s.Referrer < 0 || s.Seller < 0 {
				t.Errorf("Divide(%d, %d, %d) produced a negative leg: %+v", gross, sh[0], sh[1], s)
			}
		}
	}
}

func TestDivideRoundingFavoursSeller(t *testing.T) {
	// 1 cent split 33.33% / 33.33% cannot divide evenly. Both percentage legs
	// floor to 0 and the seller keeps the cent.
	s, err := Divide(1, 3333, 3333)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Split{Platform: 0, Referrer: 0, Seller: 1}
	if s != want {
		t.Errorf("Divide(1, 3333, 3333) = %+v, want %+v", s, want)
	}
}

func TestDivideExactPercentages(t *testing.T) {
	// 10000 cents, 20% platform, 5% referrer -> clean numbers, no rounding.
	s, err := Divide(10000, 2000, 500)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Split{Platform: 2000, Referrer: 500, Seller: 7500}
	if s != want {
		t.Errorf("Divide(10000, 2000, 500) = %+v, want %+v", s, want)
	}
}

func TestDivideRejectsBadInput(t *testing.T) {
	cases := []struct {
		name                     string
		gross                    int64
		platformBPS, referrerBPS int
	}{
		{"zero amount", 0, 1000, 0},
		{"negative amount", -500, 1000, 0},
		{"shares take everything", 1000, 9000, 1000},
		{"shares exceed total", 1000, 7000, 5000},
		{"negative share", 1000, -100, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Divide(c.gross, c.platformBPS, c.referrerBPS); err == nil {
				t.Errorf("Divide(%d, %d, %d) = nil error, want an error",
					c.gross, c.platformBPS, c.referrerBPS)
			}
		})
	}
}
