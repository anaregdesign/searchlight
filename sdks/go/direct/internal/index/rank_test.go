package index

import (
	"math/big"
	"math/rand/v2"
	"testing"
)

// Expected values computed with independent 90-digit decimal logarithms
// and rational arithmetic. Include both sides of the rounding boundary
// where binary64 division of nearly equal numbers loses precision.
func TestLogWeight(t *testing.T) {
	for _, c := range []struct{ n, df, want uint64 }{
		{1, 1, 287682072}, {2, 1, 693147181},
		{3, 2, 470003629}, {3, 1, 980829253},
		{1_000_000_000, 1, 20317800730},
		{999_999_999, 999_999_999, 1},
		{1_000_000_000, 1_000_000_000, 0},
		{68719476720, 1, 24547833392},
		{68719476720, 68719476720, 0},
		{68719476720, 22906492240, 1098612289},
		{68719476720, 1025022321, 4205318274},
	} {
		if got := logWeight(c.n, c.df); got != c.want {
			t.Errorf("logWeight(%d, %d) = %d, want %d", c.n, c.df, got, c.want)
		}
	}
}

func TestContribution(t *testing.T) {
	for _, c := range []struct{ idf, tf, dl, n, sum, want uint64 }{
		{287682072, 18, 18, 1, 18, 593344274}, // 593344273.5
		{470003629, 2, 19, 3, 33, 536513576},  // 536513576.5
		{24547833392, 8192, 8192, 68719476720, 68719476720 * 8192, 53997323698},
	} {
		if got := contribution(c.idf, c.tf, c.dl, c.n, c.sum); got != c.want {
			t.Errorf("contribution(%+v) = %d", c, got)
		}
	}
}

// Exercise both native and wide integer paths against the original formula
// with rational k1, b, average length and an independent rounding decision.
func TestRationalWeights(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 71))
	for range 1000 {
		idf := rng.Uint64N(1 << 35)
		n := rng.Uint64N(1<<36-1) + 1
		dl := rng.Uint64N(8192) + 1
		tf := rng.Uint64N(dl) + 1
		sum := rng.Uint64N((n-1)*8192+1) + dl
		rat := func(x uint64) *big.Rat { return big.NewRat(int64(x), 1) }
		avg := new(big.Rat).Quo(rat(sum), rat(n))
		correction := new(big.Rat).Quo(rat(dl), avg)
		correction.Mul(correction, big.NewRat(3, 4))
		correction.Add(correction, big.NewRat(1, 4))
		correction.Mul(correction, big.NewRat(6, 5))
		denominator := correction.Add(correction, rat(tf))
		exact := new(big.Rat).Mul(rat(idf*tf), big.NewRat(11, 5))
		exact.Quo(exact, denominator)
		want := new(big.Int).Div(exact.Num(), exact.Denom()).Uint64()
		cmp := exact.Cmp(big.NewRat(int64(2*want+1), 2))
		if cmp > 0 || cmp == 0 && want%2 == 1 {
			want++
		}
		if got := contribution(idf, tf, dl, n, sum); got != want {
			t.Fatalf("I=%d tf=%d dl=%d n=%d S=%d: got %d, want %d", idf, tf, dl, n, sum, got, want)
		}
	}
}
