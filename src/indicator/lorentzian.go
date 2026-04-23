package indicator

import (
	"alpaca-bot/src/data"
	"math"
)

// Settings mirrors the PineScript Settings type.
type Settings struct {
	NeighborsCount int // k in KNN  (default 8)
	MaxBarsBack    int // history window (default 2000)
	FeatureCount   int // 2–5        (default 5)

	// Feature selection (each is one of "RSI","WT","CCI","ADX")
	F1       string
	F1A, F1B int
	F2       string
	F2A, F2B int
	F3       string
	F3A, F3B int
	F4       string
	F4A, F4B int
	F5       string
	F5A, F5B int

	// Filters
	UseVolatilityFilter bool
	UseRegimeFilter     bool
	UseADXFilter        bool
	RegimeThreshold     float64
	ADXThreshold        int

	// Kernel
	UseKernelFilter    bool
	UseKernelSmoothing bool
	KernelH            int     // lookback (default 8)
	KernelR            float64 // relative weighting (default 8)
	KernelX            int     // regression level  (default 25)
	KernelLag          int     // lag for crossover (default 2)

	// Trend filters
	UseEMAFilter bool
	EMAPeriod    int
	UseSMAFilter bool
	SMAPeriod    int

	// Exit style
	UseDynamicExits bool
}

// DefaultSettings returns the PineScript defaults.
func DefaultSettings() Settings {
	return Settings{
		NeighborsCount: 8,
		MaxBarsBack:    10000,
		FeatureCount:   5,
		F1:             "RSI", F1A: 14, F1B: 1,
		F2: "WT", F2A: 10, F2B: 11,
		F3: "CCI", F3A: 20, F3B: 1,
		F4: "ADX", F4A: 20, F4B: 2,
		F5: "RSI", F5A: 9, F5B: 1,
		UseVolatilityFilter: true,
		UseRegimeFilter:     true,
		UseADXFilter:        false,
		RegimeThreshold:     1,
		ADXThreshold:        20,
		UseKernelFilter:     true,
		UseKernelSmoothing:  false,
		KernelH:             8,
		KernelR:             8,
		KernelX:             25,
		KernelLag:           2,
		UseEMAFilter:        false,
		EMAPeriod:           200,
		UseSMAFilter:        false,
		SMAPeriod:           200,
		UseDynamicExits:     false,
	}
}

// Result is returned for every bar passed to Indicator.Update.
type Result struct {
	Signal Signal

	// Entry / exit flags (equivalent to PineScript startLongTrade etc.)
	StartLongTrade  bool
	StartShortTrade bool
	EndLongTrade    bool
	EndShortTrade   bool

	// ML raw vote sum (−k … +k)
	Prediction float64

	// Kernel estimates
	KernelEstimate float64
	KernelSignals  KernelSignals
}

// Indicator is a stateful Lorentzian Classification model.
// Append bars one at a time via Update; it maintains its own ring buffers.
type Indicator struct {
	cfg Settings

	// price history (ascending, index 0 = oldest retained bar)
	closes []float64
	highs  []float64
	lows   []float64
	opens  []float64
	hlc3   []float64
	ohlc4  []float64

	// fArr[k][i] = feature k value as-of bar i (computed when bar i was current).
	// This is the caching that makes the KNN loop O(n) instead of O(n³).
	fArr [5][]float64

	// training labels for each historical bar (direction.long/short/neutral)
	yTrain []int

	// KNN state
	lastDistance float64
	distances    []float64
	predictions  []float64

	// previous signal for persistent signal logic
	prevSignal Signal

	// bars-held counter
	barsHeld int

	// kernel state ring (last 3 yhat1, last 2 yhat2)
	kState KernelState

	// entry tracking for exit logic
	lastLongBar  int
	lastShortBar int
	barIndex     int
}

// New creates an Indicator with the given settings.
func New(cfg Settings) *Indicator {
	if cfg.NeighborsCount <= 0 {
		cfg.NeighborsCount = 8
	}
	if cfg.MaxBarsBack <= 0 {
		cfg.MaxBarsBack = 2000
	}
	if cfg.FeatureCount < 2 || cfg.FeatureCount > 5 {
		cfg.FeatureCount = 5
	}
	if cfg.KernelH < 1 {
		cfg.KernelH = 8
	}
	if cfg.KernelR <= 0 {
		cfg.KernelR = 8
	}
	if cfg.KernelX < 1 {
		cfg.KernelX = 25
	}
	if cfg.KernelLag < 1 {
		cfg.KernelLag = 1
	}
	return &Indicator{
		cfg:          cfg,
		lastDistance: -1,
		lastLongBar:  -1,
		lastShortBar: -1,
	}
}

// Compute ingests one closed bar and returns the indicator result for that bar.
// Bars must be fed in chronological order.
func (ind *Indicator) Compute(b data.Bar) Result {
	ind.barIndex++
	// Append to history
	ind.closes = append(ind.closes, b.Close)
	ind.highs = append(ind.highs, b.High)
	ind.lows = append(ind.lows, b.Low)
	ind.opens = append(ind.opens, b.Open)
	ind.hlc3 = append(ind.hlc3, (b.High+b.Low+b.Close)/3)
	ind.ohlc4 = append(ind.ohlc4, (b.Open+b.High+b.Low+b.Close)/4)

	n := len(ind.closes)

	// Training label: matches PineScript
	//   y_train_series = src[4] < src[0] ? direction.short : src[4] > src[0] ? direction.long : direction.neutral
	// where direction.short=-1 and direction.long=1.
	// i.e. price rose over 4 bars → Short label (-1); price fell → Long label (+1).
	label := 0
	if n >= 5 {
		prev4 := ind.closes[n-5]
		curr := ind.closes[n-1]
		if curr > prev4 {
			label = -1 // price went UP → SHORT label
		} else if curr < prev4 {
			label = 1 // price went DOWN → LONG label
		}
	}
	ind.yTrain = append(ind.yTrain, label)

	// Trim history to maxBarsBack
	cap := ind.cfg.MaxBarsBack
	if n > cap {
		trim := n - cap
		ind.closes = ind.closes[trim:]
		ind.highs = ind.highs[trim:]
		ind.lows = ind.lows[trim:]
		ind.opens = ind.opens[trim:]
		ind.hlc3 = ind.hlc3[trim:]
		ind.ohlc4 = ind.ohlc4[trim:]
		ind.yTrain = ind.yTrain[trim:]
		for k := 0; k < 5; k++ {
			if len(ind.fArr[k]) >= trim {
				ind.fArr[k] = ind.fArr[k][trim:]
			}
		}
		n = cap
	}

	// Compute current bar's features using the now-trimmed price arrays and
	// cache them. This is O(n) once — KNN lookups below are then O(1).
	curF := [5]float64{
		ind.feature(ind.cfg.F1, ind.cfg.F1A, ind.cfg.F1B),
		ind.feature(ind.cfg.F2, ind.cfg.F2A, ind.cfg.F2B),
		ind.feature(ind.cfg.F3, ind.cfg.F3A, ind.cfg.F3B),
		ind.feature(ind.cfg.F4, ind.cfg.F4A, ind.cfg.F4B),
		ind.feature(ind.cfg.F5, ind.cfg.F5A, ind.cfg.F5B),
	}
	for k := 0; k < 5; k++ {
		ind.fArr[k] = append(ind.fArr[k], curF[k])
	}

	// Need a minimum of bars before predictions are meaningful.
	minBars := 30
	if n < minBars {
		return Result{Signal: Neutral}
	}

	// Current bar's features are already in curF (cached above).
	fs := curF

	// ── ANN with Lorentzian distance ──────────────────────────────────────
	sizeLoop := n - 1
	if sizeLoop > ind.cfg.MaxBarsBack-1 {
		sizeLoop = ind.cfg.MaxBarsBack - 1
	}
	ind.lastDistance = -1

	for i := 0; i < sizeLoop; i++ {
		if i%4 == 0 { // skip non-modulo bars (matches PineScript i%4 guard)
			continue
		}
		// Historical feature snapshot at bar i (offset from end of slice)
		histIdx := n - 1 - i
		if histIdx < 0 {
			break
		}
		// O(1) lookup — feature was cached when histIdx was the current bar.
		hf := [5]float64{ind.fArr[0][histIdx], ind.fArr[1][histIdx], ind.fArr[2][histIdx], ind.fArr[3][histIdx], ind.fArr[4][histIdx]}
		d := ind.lorentzianDistance(fs, hf)
		if d >= ind.lastDistance {
			ind.lastDistance = d
			ind.distances = append(ind.distances, d)
			ind.predictions = append(ind.predictions, float64(ind.yTrain[histIdx]))
			if len(ind.predictions) > ind.cfg.NeighborsCount {
				// Override lastDistance with the value at 75th percentile of current window
				pivotIdx := int(math.Round(float64(ind.cfg.NeighborsCount) * 3 / 4))
				if pivotIdx < len(ind.distances) {
					ind.lastDistance = ind.distances[pivotIdx]
				}
				ind.distances = ind.distances[1:]
				ind.predictions = ind.predictions[1:]
			}
		}
	}

	prediction := sumSlice(ind.predictions)

	// ── Filters ───────────────────────────────────────────────────────────
	volOK := filterVolatility(ind.highs, ind.lows, ind.closes, ind.cfg.UseVolatilityFilter)
	regimeOK := filterRegime(ind.ohlc4, ind.cfg.RegimeThreshold, ind.cfg.UseRegimeFilter)
	adxOK := filterADX(ind.highs, ind.lows, ind.closes, 14, ind.cfg.ADXThreshold, ind.cfg.UseADXFilter)
	filterAll := volOK && regimeOK && adxOK

	// ── Signal ────────────────────────────────────────────────────────────
	var sig Signal
	switch {
	case prediction > 0 && filterAll:
		sig = Long
	case prediction < 0 && filterAll:
		sig = Short
	default:
		sig = ind.prevSignal
	}

	// ── Trend filters (EMA / SMA) ─────────────────────────────────────────
	isEmaUp := !ind.cfg.UseEMAFilter || ind.closes[n-1] > ema(ind.closes, ind.cfg.EMAPeriod)[n-1]
	isEmaDown := !ind.cfg.UseEMAFilter || ind.closes[n-1] < ema(ind.closes, ind.cfg.EMAPeriod)[n-1]
	isSmaUp := !ind.cfg.UseSMAFilter || ind.closes[n-1] > sma(ind.closes, ind.cfg.SMAPeriod)
	isSmaDown := !ind.cfg.UseSMAFilter || ind.closes[n-1] < sma(ind.closes, ind.cfg.SMAPeriod)

	// ── Bars-held counter ─────────────────────────────────────────────────
	if sig != ind.prevSignal {
		ind.barsHeld = 0
	} else {
		ind.barsHeld++
	}

	isDifferent := sig != ind.prevSignal
	isBuySignal := sig == Long && isEmaUp && isSmaUp
	isSellSignal := sig == Short && isEmaDown && isSmaDown
	isNewBuy := isBuySignal && isDifferent
	isNewSell := isSellSignal && isDifferent

	// ── Kernel regression ─────────────────────────────────────────────────
	yhat1 := rationalQuadratic(ind.closes, ind.cfg.KernelH, ind.cfg.KernelR, ind.cfg.KernelX)
	lagH := ind.cfg.KernelH - ind.cfg.KernelLag
	if lagH < 1 {
		lagH = 1
	}
	yhat2 := gaussian(ind.closes, lagH, ind.cfg.KernelX)

	// Shift kernel state
	ind.kState.YHat1[2] = ind.kState.YHat1[1]
	ind.kState.YHat1[1] = ind.kState.YHat1[0]
	ind.kState.YHat1[0] = yhat1
	ind.kState.YHat2[1] = ind.kState.YHat2[0]
	ind.kState.YHat2[0] = yhat2

	ks := kernelSignals(ind.kState)

	isBullish := !ind.cfg.UseKernelFilter || func() bool {
		if ind.cfg.UseKernelSmoothing {
			return ks.IsBullishSmooth
		}
		return ks.IsBullishRate
	}()
	isBearish := !ind.cfg.UseKernelFilter || func() bool {
		if ind.cfg.UseKernelSmoothing {
			return ks.IsBearishSmooth
		}
		return ks.IsBearishRate
	}()

	alertBullish := func() bool {
		if ind.cfg.UseKernelSmoothing {
			return ks.IsBullishCross
		}
		return ks.IsBullishChange
	}()
	alertBearish := func() bool {
		if ind.cfg.UseKernelSmoothing {
			return ks.IsBearishCross
		}
		return ks.IsBearishChange
	}()

	// ── Entry signals ─────────────────────────────────────────────────────
	startLong := isNewBuy && isBullish && isEmaUp && isSmaUp
	startShort := isNewSell && isBearish && isEmaDown && isSmaDown

	if startLong {
		ind.lastLongBar = ind.barIndex
	}
	if startShort {
		ind.lastShortBar = ind.barIndex
	}

	// ── Exit signals ──────────────────────────────────────────────────────
	// Fixed exits (strict): triggered 4 bars after an entry
	isHeld4 := ind.barsHeld == 4
	isHeldLt4 := ind.barsHeld > 0 && ind.barsHeld < 4

	// For strict exit we need to know what signal was active 4 bars ago.
	// We approximate using the lastLong/ShortBar bookkeeping.
	wasLastLong := ind.lastLongBar >= 0 && ind.barIndex-ind.lastLongBar <= 4
	wasLastShort := ind.lastShortBar >= 0 && ind.barIndex-ind.lastShortBar <= 4

	endLongStrict := ((isHeld4 && wasLastLong) || (isHeldLt4 && isNewSell && wasLastLong)) && boolToInt(startLong) == 0
	endShortStrict := ((isHeld4 && wasLastShort) || (isHeldLt4 && isNewBuy && wasLastShort)) && boolToInt(startShort) == 0

	// Dynamic exits: close on kernel direction reversal when the kernel exit
	// comes AFTER the entry (barssince logic approximated below).
	isDynValid := !ind.cfg.UseEMAFilter && !ind.cfg.UseSMAFilter && !ind.cfg.UseKernelSmoothing
	endLongDyn := ks.IsBearishChange && alertBearish
	endShortDyn := ks.IsBullishChange && alertBullish
	_ = isDynValid

	endLong := endLongStrict
	endShort := endShortStrict
	if ind.cfg.UseDynamicExits && isDynValid {
		endLong = endLongDyn
		endShort = endShortDyn
	}

	// ── Advance state ─────────────────────────────────────────────────────
	ind.prevSignal = sig

	return Result{
		Signal:          sig,
		StartLongTrade:  startLong,
		StartShortTrade: startShort,
		EndLongTrade:    endLong,
		EndShortTrade:   endShort,
		Prediction:      prediction,
		KernelEstimate:  yhat1,
		KernelSignals:   ks,
	}
}

// ── internal helpers ──────────────────────────────────────────────────────────

// feature computes a normalized feature value from the current history slice.
func (ind *Indicator) feature(name string, a, b int) float64 {
	switch name {
	case "RSI":
		return nRSI(ind.closes, a, b)
	case "WT":
		return nWT(ind.hlc3, a, b)
	case "CCI":
		return nCCI(ind.closes, a, b)
	case "ADX":
		return nADX(ind.highs, ind.lows, ind.closes, a)
	default:
		return nRSI(ind.closes, a, b)
	}
}

// lorentzianDistance computes the sum of log(1+|f_cur - f_hist|) for all
// active features — identical to get_lorentzian_distance in PineScript.
func (ind *Indicator) lorentzianDistance(cur, hist [5]float64) float64 {
	d := 0.0
	for i := 0; i < ind.cfg.FeatureCount; i++ {
		d += math.Log(1 + math.Abs(cur[i]-hist[i]))
	}
	return d
}

func sumSlice(s []float64) float64 {
	var t float64
	for _, v := range s {
		t += v
	}
	return t
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ── Handler interface ─────────────────────────────────────────────────────────

func (ind *Indicator) Name() string { return "lorentzian" }

// Update implements Handler; wraps Compute and returns the common Output type.
func (ind *Indicator) Update(b data.Bar) Output {
	r := ind.Compute(b)
	return Output{
		Signal: r.Signal,
		Values: map[string]float64{
			"prediction":    r.Prediction,
			"kernel":        r.KernelEstimate,
			"kernelBullish": boolF(r.KernelSignals.IsBullishRate),
			"startLong":     boolF(r.StartLongTrade),
			"startShort":    boolF(r.StartShortTrade),
			"endLong":       boolF(r.EndLongTrade),
			"endShort":      boolF(r.EndShortTrade),
		},
	}
}

// Reset clears all accumulated state so the indicator can be replayed.
func (ind *Indicator) Reset() {
	*ind = *New(ind.cfg)
}

func boolF(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func init() {
	Register("lorentzian", func(params map[string]interface{}) (Handler, error) {
		cfg := DefaultSettings()
		if v, ok := intParam(params, "neighborsCount"); ok {
			cfg.NeighborsCount = v
		}
		if v, ok := intParam(params, "maxBarsBack"); ok {
			cfg.MaxBarsBack = v
		}
		if v, ok := intParam(params, "featureCount"); ok {
			cfg.FeatureCount = v
		}
		if v, ok := intParam(params, "kernelH"); ok {
			cfg.KernelH = v
		}
		if v, ok := floatParam(params, "kernelR"); ok {
			cfg.KernelR = v
		}
		if v, ok := boolParam(params, "useKernelFilter"); ok {
			cfg.UseKernelFilter = v
		}
		if v, ok := boolParam(params, "useVolatilityFilter"); ok {
			cfg.UseVolatilityFilter = v
		}
		if v, ok := boolParam(params, "useRegimeFilter"); ok {
			cfg.UseRegimeFilter = v
		}
		return New(cfg), nil
	})
}

// ── param helpers ─────────────────────────────────────────────────────────────

func intParam(p map[string]interface{}, key string) (int, bool) {
	v, ok := p[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case float64:
		return int(n), true
	}
	return 0, false
}

func floatParam(p map[string]interface{}, key string) (float64, bool) {
	v, ok := p[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	}
	return 0, false
}

func boolParam(p map[string]interface{}, key string) (bool, bool) {
	v, ok := p[key]
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}
