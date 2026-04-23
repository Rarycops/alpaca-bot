package indicator

import "math"

// ── Normalized feature helpers ────────────────────────────────────────────────
// Each function returns a value normalized to approximately [0, 1] using a
// Rescaled Moving Average (RMA) identical to the PineScript MLExtensions
// n_rsi / n_wt / n_cci / n_adx implementations.

// rma computes Wilder's Running Moving Average over a float slice (ascending
// chronological order, index 0 = oldest).
func rma(src []float64, period int) []float64 {
	if len(src) == 0 || period <= 0 {
		return nil
	}
	out := make([]float64, len(src))
	alpha := 1.0 / float64(period)
	out[0] = src[0]
	for i := 1; i < len(src); i++ {
		out[i] = alpha*src[i] + (1-alpha)*out[i-1]
	}
	return out
}

// ema computes an Exponential Moving Average.
func ema(src []float64, period int) []float64 {
	if len(src) == 0 || period <= 0 {
		return nil
	}
	out := make([]float64, len(src))
	k := 2.0 / float64(period+1)
	out[0] = src[0]
	for i := 1; i < len(src); i++ {
		out[i] = src[i]*k + out[i-1]*(1-k)
	}
	return out
}

// sma computes a Simple Moving Average.
func sma(src []float64, period int) float64 {
	if len(src) < period {
		period = len(src)
	}
	var s float64
	for _, v := range src[len(src)-period:] {
		s += v
	}
	return s / float64(period)
}

// stdev computes population standard deviation over src.
func stdev(src []float64, period int) float64 {
	if len(src) < period {
		period = len(src)
	}
	slice := src[len(src)-period:]
	mean := sma(slice, period)
	var variance float64
	for _, v := range slice {
		d := v - mean
		variance += d * d
	}
	return math.Sqrt(variance / float64(period))
}

// rescale maps v from [oldMin,oldMax] → [newMin,newMax].
func rescale(v, oldMin, oldMax, newMin, newMax float64) float64 {
	if oldMax == oldMin {
		return newMin
	}
	return newMin + (v-oldMin)*(newMax-newMin)/(oldMax-oldMin)
}

// nRSI returns normalized RSI in [0,1].
// Matches ml.n_rsi(source, f_paramA, f_paramB) in PineScript.
func nRSI(closes []float64, period, smoothing int) float64 {
	if len(closes) < period+1 {
		return 0.5
	}
	// compute raw RSI
	gains := make([]float64, len(closes))
	losses := make([]float64, len(closes))
	for i := 1; i < len(closes); i++ {
		d := closes[i] - closes[i-1]
		if d > 0 {
			gains[i] = d
		} else {
			losses[i] = -d
		}
	}
	avgGain := rma(gains, period)
	avgLoss := rma(losses, period)

	last := len(closes) - 1
	if avgLoss[last] == 0 {
		return 1.0
	}
	rs := avgGain[last] / avgLoss[last]
	rsiVal := 100 - 100/(1+rs)

	// smooth over `smoothing` bars (EMA of rsi series)
	rsiSeries := make([]float64, len(closes))
	for i := 1; i < len(closes); i++ {
		ag := avgGain[i]
		al := avgLoss[i]
		if al == 0 {
			rsiSeries[i] = 100
		} else {
			rsiSeries[i] = 100 - 100/(1+ag/al)
		}
	}
	smoothed := ema(rsiSeries, smoothing)
	_ = rsiVal
	return rescale(smoothed[last], 0, 100, 0, 1)
}

// nWT returns normalized Wave Trend oscillator in [0,1].
// Matches ml.n_wt(source, f_paramA, f_paramB).
func nWT(hlc3 []float64, channelLen, avgLen int) float64 {
	if len(hlc3) < channelLen+avgLen {
		return 0.5
	}
	esa := ema(hlc3, channelLen)
	d := make([]float64, len(hlc3))
	for i := range hlc3 {
		d[i] = math.Abs(hlc3[i] - esa[i])
	}
	de := ema(d, channelLen)
	ci := make([]float64, len(hlc3))
	for i := range hlc3 {
		if de[i] == 0 {
			ci[i] = 0
		} else {
			ci[i] = (hlc3[i] - esa[i]) / (0.015 * de[i])
		}
	}
	wt1 := ema(ci, avgLen)
	wt2 := sma(wt1, 4)
	last := len(hlc3) - 1
	wt := wt1[last] - wt2
	return rescale(wt, -100, 100, 0, 1)
}

// nCCI returns normalized CCI in [0,1].
// Matches ml.n_cci(source, f_paramA, f_paramB).
func nCCI(closes []float64, period, smoothing int) float64 {
	if len(closes) < period {
		return 0.5
	}
	mean := sma(closes, period)
	dev := stdev(closes, period)
	if dev == 0 {
		return 0.5
	}
	last := closes[len(closes)-1]
	cci := (last - mean) / (0.015 * dev)

	// PineScript smooths CCI with an EMA
	cciSeries := make([]float64, len(closes))
	for i := period - 1; i < len(closes); i++ {
		m := sma(closes[:i+1], period)
		d := stdev(closes[:i+1], period)
		if d == 0 {
			cciSeries[i] = 0
		} else {
			cciSeries[i] = (closes[i] - m) / (0.015 * d)
		}
	}
	smoothed := ema(cciSeries, smoothing)
	_ = cci
	return rescale(smoothed[len(smoothed)-1], -200, 200, 0, 1)
}

// nADX returns normalized ADX in [0,1].
// Matches ml.n_adx(high, low, close, f_paramA).
func nADX(highs, lows, closes []float64, period int) float64 {
	n := len(closes)
	if n < period+1 {
		return 0.5
	}
	trArr := make([]float64, n)
	dmPArr := make([]float64, n)
	dmMArr := make([]float64, n)
	for i := 1; i < n; i++ {
		hl := highs[i] - lows[i]
		hpc := math.Abs(highs[i] - closes[i-1])
		lpc := math.Abs(lows[i] - closes[i-1])
		trArr[i] = math.Max(hl, math.Max(hpc, lpc))

		upMove := highs[i] - highs[i-1]
		downMove := lows[i-1] - lows[i]
		if upMove > downMove && upMove > 0 {
			dmPArr[i] = upMove
		}
		if downMove > upMove && downMove > 0 {
			dmMArr[i] = downMove
		}
	}
	atr := rma(trArr, period)
	diP := make([]float64, n)
	diM := make([]float64, n)
	smDMP := rma(dmPArr, period)
	smDMM := rma(dmMArr, period)
	for i := range closes {
		if atr[i] != 0 {
			diP[i] = 100 * smDMP[i] / atr[i]
			diM[i] = 100 * smDMM[i] / atr[i]
		}
	}
	dx := make([]float64, n)
	for i := range closes {
		sum := diP[i] + diM[i]
		if sum != 0 {
			dx[i] = 100 * math.Abs(diP[i]-diM[i]) / sum
		}
	}
	adxArr := rma(dx, period)
	return rescale(adxArr[n-1], 0, 100, 0, 1)
}
