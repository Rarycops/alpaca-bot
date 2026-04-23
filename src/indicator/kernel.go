package indicator

import "math"

// rationalQuadratic computes the Nadaraya-Watson Rational Quadratic kernel
// estimate at the last bar.
//
//	h = lookback window
//	r = relative weighting
//	x = regression level (start offset)
//
// Matches kernels.rationalQuadratic(source, h, r, x) in PineScript.
func rationalQuadratic(src []float64, h int, r float64, x int) float64 {
	n := len(src)
	if n == 0 {
		return 0
	}
	var num, den float64
	for i := 0; i < n; i++ {
		t := float64(n-1-i+x) / float64(h)
		w := math.Pow(1+t*t/(2*r), -r)
		num += w * src[i]
		den += w
	}
	if den == 0 {
		return src[n-1]
	}
	return num / den
}

// gaussian computes the Nadaraya-Watson Gaussian kernel estimate at the last bar.
//
// Matches kernels.gaussian(source, h-lag, x) in PineScript.
func gaussian(src []float64, h int, x int) float64 {
	n := len(src)
	if n == 0 {
		return 0
	}
	var num, den float64
	for i := 0; i < n; i++ {
		t := float64(n-1-i+x) / float64(h)
		w := math.Exp(-0.5 * t * t)
		num += w * src[i]
		den += w
	}
	if den == 0 {
		return src[n-1]
	}
	return num / den
}

// KernelState holds the last two values of each kernel estimate needed to
// detect rate-of-change and crossover signals — equivalent to the yhat1[1],
// yhat1[2] lookbacks in PineScript.
type KernelState struct {
	// RQ kernel estimates: [0]=current, [1]=prev, [2]=two bars ago
	YHat1 [3]float64
	// Gaussian kernel estimate: [0]=current, [1]=prev
	YHat2 [2]float64
}

// KernelSignals derives the boolean signals that gate entries/exits.
type KernelSignals struct {
	IsBullishRate   bool
	IsBearishRate   bool
	IsBullishChange bool // rate just flipped bullish
	IsBearishChange bool // rate just flipped bearish
	IsBullishCross  bool // yhat2 crossed over yhat1
	IsBearishCross  bool // yhat2 crossed under yhat1
	IsBullishSmooth bool // yhat2 >= yhat1
	IsBearishSmooth bool // yhat2 <= yhat1
}

func kernelSignals(s KernelState) KernelSignals {
	wasBullish := s.YHat1[2] < s.YHat1[1]
	wasBearish := s.YHat1[2] > s.YHat1[1]
	isBullish := s.YHat1[1] < s.YHat1[0]
	isBearish := s.YHat1[1] > s.YHat1[0]

	// crossover: yhat2 goes from below yhat1 to above
	crossOver := s.YHat2[1] < s.YHat1[1] && s.YHat2[0] >= s.YHat1[0]
	// crossunder: yhat2 goes from above yhat1 to below
	crossUnder := s.YHat2[1] > s.YHat1[1] && s.YHat2[0] <= s.YHat1[0]

	return KernelSignals{
		IsBullishRate:   isBullish,
		IsBearishRate:   isBearish,
		IsBullishChange: isBullish && wasBearish,
		IsBearishChange: isBearish && wasBullish,
		IsBullishCross:  crossOver,
		IsBearishCross:  crossUnder,
		IsBullishSmooth: s.YHat2[0] >= s.YHat1[0],
		IsBearishSmooth: s.YHat2[0] <= s.YHat1[0],
	}
}
