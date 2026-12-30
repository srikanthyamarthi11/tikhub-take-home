// Package money holds amount arithmetic in int64 minor units (cents).
// No float64 anywhere: 0.01 is not representable, so splitting would drift.
package money

import "errors"

// BPS is one hundred percent expressed in basis points.
const BPS = 10000

var (
	ErrNonPositiveAmount = errors.New("money: amount must be positive")
	ErrBadShare          = errors.New("money: shares must be in [0,BPS) and leave a seller share")
)

// Split is how one order's gross amount divides between the three parties.
type Split struct {
	Platform int64
	Referrer int64
	Seller   int64
}

// Total returns the sum of the legs. Callers assert this equals the gross.
func (s Split) Total() int64 { return s.Platform + s.Referrer + s.Seller }

// Divide splits gross between platform, referrer and seller. Platform and
// referrer legs floor and the seller takes the remainder, so the legs sum to
// gross by construction and rounding dust favours the seller, not the platform.
func Divide(gross int64, platformBPS, referrerBPS int) (Split, error) {
	if gross <= 0 {
		return Split{}, ErrNonPositiveAmount
	}
	if platformBPS < 0 || referrerBPS < 0 || platformBPS+referrerBPS >= BPS {
		return Split{}, ErrBadShare
	}

	// Overflow-safe: an order would need to exceed ~9.2e14 cents.
	platform := gross * int64(platformBPS) / BPS
	referrer := gross * int64(referrerBPS) / BPS
	seller := gross - platform - referrer

	return Split{Platform: platform, Referrer: referrer, Seller: seller}, nil
}
