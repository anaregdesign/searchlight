package index

import (
	"math/big"
	"math/bits"
)

// logWeight returns roundEven(1e9 * ln((2*N+2)/(2*df+1))). It is evaluated
// once per distinct document frequency, never in the candidate loop.
func logWeight(n, df uint64) uint64 {
	p, q := 2*n+2, 2*df+1
	// 1 <= p/q < 2 after taking out powers of two.
	var exponent uint64
	for p >= 2*q {
		q *= 2
		exponent++
	}
	for precision := uint(64); ; precision *= 2 {
		unit := new(big.Int).Lsh(big.NewInt(1), precision)
		lo, err := logInterval(p, q, unit)
		if exponent != 0 {
			ln2, e := logInterval(2, 1, unit)
			lo.Add(lo, ln2.Mul(ln2, new(big.Int).SetUint64(exponent)))
			err += e * exponent
		}
		hi := new(big.Int).Add(lo, new(big.Int).SetUint64(err))
		if v := roundEven(lo, unit); v == roundEven(hi, unit) {
			return v
		}
	}
}

// logInterval bounds 1e9*unit*ln(p/q) using 2*atanh(x), x=(p-q)/(p+q)
// in [0,1/3]. Each fixed-point power rounds down. Its error is less than
// 1 + 1/9 + ... = 9/8, so dividing by an odd integer and flooring loses
// less than 3 per term. Once power reaches zero, the entire omitted tail
// is below (9/8)^2 < 2. The returned integer bound is conservative.
func logInterval(p, q uint64, unit *big.Int) (*big.Int, uint64) {
	a, b := new(big.Int).SetUint64(p-q), new(big.Int).SetUint64(p+q)
	power := new(big.Int).Mul(unit, big.NewInt(2_000_000_000))
	power.Quo(power.Mul(power, a), b)
	a.Mul(a, a)
	b.Mul(b, b)
	var term, divisor, sum big.Int
	err := uint64(2)
	for i := uint64(1); power.Sign() != 0; i += 2 {
		term.Quo(power, divisor.SetUint64(i))
		sum.Add(&sum, &term)
		power.Quo(power.Mul(power, a), b)
		err += 3
	}
	return &sum, err
}

func roundEven(numerator, denominator *big.Int) uint64 {
	var q, r big.Int
	q.QuoRem(numerator, denominator, &r)
	v := q.Uint64()
	if cmp := r.Lsh(&r, 1).Cmp(denominator); cmp > 0 || (cmp == 0 && v&1 != 0) {
		v++
	}
	return v
}

// All inputs are validated under SL-09. The numerator needs at most 102
// bits. The quotient is below 2.2*I, so Div64 cannot overflow even if all
// query terms are present. Use the general path for a two-word denominator.
func contribution(idf, tf, dl, n, sum uint64) uint64 {
	nh, nl := bits.Mul64(idf*22*tf, sum)
	dh, dlower := bits.Mul64(10*tf+3, sum)
	dlower, carry := bits.Add64(dlower, 9*dl*n, 0)
	dh += carry
	if dh != 0 {
		return roundEven(wide(nh, nl), wide(dh, dlower))
	}
	quotient, remainder := bits.Div64(nh, nl, dlower)
	if remainder > dlower-remainder || (remainder == dlower-remainder && quotient&1 != 0) {
		quotient++
	}
	return quotient
}

func wide(hi, lo uint64) *big.Int {
	n := new(big.Int).SetUint64(hi)
	return n.Or(n.Lsh(n, 64), new(big.Int).SetUint64(lo))
}
