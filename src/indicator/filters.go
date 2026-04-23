package indicator

import "math"

// filterVolatility returns true when the current bar's range is within a
// normal volatility band (recent ATR is not extreme).
// Matches ml.filter_volatility(1, 10, use) in PineScript.
func filterVolatility(highs, lows, closes []float64, use bool) bool {
	if !use {
		return true
	}
	n := len(closes)
	if n < 11 {
		return true
	}
	// recent ATR (period=1) smoothed via rma over 10 bars
	tr := make([]float64, n)
	for i := 1; i < n; i++ {
		tr[i] = math.Max(highs[i]-lows[i],
			math.Max(math.Abs(highs[i]-closes[i-1]),
				math.Abs(lows[i]-closes[i-1])))
	}
	atr1 := rma(tr, 1)
	atr10 := rma(tr, 10)
	last := n - 1
	return atr1[last] < atr10[last]*2.5
}

// filterRegime returns true when the market is trending (not ranging).
// Matches ml.regime_filter(ohlc4, threshold, use) from jdehorty/MLExtensions.
//
// The KLMF (Kalman-like Moving Filter) accumulates the change in squared price:
//
//	klmf = 0.2*(src² − src[1]²) + 0.8*klmf[1]
//
// Combined with a slope-persistence check: absCurr > 0.5*absPrev.
// With the default threshold of -0.1 this filter is very permissive, only
// blocking conditions where the smoothed momentum is strongly negative for
// many consecutive bars.
func filterRegime(ohlc4 []float64, threshold float64, use bool) bool {
	if !use {
		return true
	}
	n := len(ohlc4)
	if n < 3 {
		return true
	}
	// Build KLMF incrementally over the full history.
	klmf := 0.0
	for i := 1; i < n; i++ {
		v1 := ohlc4[i] * ohlc4[i]
		v2 := ohlc4[i-1] * ohlc4[i-1]
		klmf = 0.2*(v1-v2) + 0.8*klmf
	}
	// Slope-persistence gate: recent move must exceed half the prior move.
	absCurr := math.Abs(ohlc4[n-1] - ohlc4[n-2])
	absPrev := math.Abs(ohlc4[n-2] - ohlc4[n-3])
	slopePer := absCurr > 0.5*absPrev
	return slopePer && klmf > threshold
}

// filterADX returns true when ADX exceeds the threshold (trending market).
// Matches ml.filter_adx(source, 14, threshold, use).
func filterADX(highs, lows, closes []float64, period, threshold int, use bool) bool {
	if !use {
		return true
	}
	adx := nADX(highs, lows, closes, period)
	return adx*100 > float64(threshold)
}
