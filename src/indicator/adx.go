package indicator

import (
	"alpaca-bot/src/data"
	"math"
)

// adxHandler implements Handler for the Average Directional Index (ADX).
// Outputs: "adx", "diPlus", "diMinus" — all in the 0–100 range.
type adxHandler struct {
	period int

	// incremental Wilder RMA state
	rmaATR    float64
	rmaDMP    float64
	rmaDMM    float64
	rmaADX    float64
	prevHigh  float64
	prevLow   float64
	prevClose float64
	count     int
	adxCount  int

	// last full-bar values for adx smoothing
	prevDX float64
}

func newADXHandler(period int) *adxHandler {
	if period <= 0 {
		period = 14
	}
	return &adxHandler{period: period}
}

func (h *adxHandler) Name() string { return "adx" }
func (h *adxHandler) Reset()       { *h = *newADXHandler(h.period) }

func (h *adxHandler) Update(b data.Bar) Output {
	p := float64(h.period)

	if h.count == 0 {
		// Seed: no previous bar yet
		h.prevHigh = b.High
		h.prevLow = b.Low
		h.prevClose = b.Close
		h.count++
		return Output{Values: map[string]float64{"adx": 0, "diPlus": 0, "diMinus": 0}}
	}

	// True Range
	tr := math.Max(b.High-b.Low,
		math.Max(math.Abs(b.High-h.prevClose),
			math.Abs(b.Low-h.prevClose)))

	// Directional Movement
	upMove := b.High - h.prevHigh
	downMove := h.prevLow - b.Low
	var dmp, dmm float64
	if upMove > downMove && upMove > 0 {
		dmp = upMove
	}
	if downMove > upMove && downMove > 0 {
		dmm = downMove
	}

	h.prevHigh = b.High
	h.prevLow = b.Low
	h.prevClose = b.Close
	h.count++

	// Wilder RMA (running average = rma[prev]*(p-1)/p + val/p)
	alpha := 1.0 / p
	if h.count == 2 {
		// first real bar: seed the RMAs
		h.rmaATR = tr
		h.rmaDMP = dmp
		h.rmaDMM = dmm
	} else {
		h.rmaATR = h.rmaATR*(p-1)/p + tr
		h.rmaDMP = h.rmaDMP*(p-1)/p + dmp
		h.rmaDMM = h.rmaDMM*(p-1)/p + dmm
	}
	_ = alpha

	var diPlus, diMinus, dx float64
	if h.rmaATR != 0 {
		diPlus = 100 * h.rmaDMP / h.rmaATR
		diMinus = 100 * h.rmaDMM / h.rmaATR
	}
	sum := diPlus + diMinus
	if sum != 0 {
		dx = 100 * math.Abs(diPlus-diMinus) / sum
	}

	// ADX = Wilder RMA of DX
	h.adxCount++
	if h.adxCount == 1 {
		h.rmaADX = dx
	} else {
		h.rmaADX = h.rmaADX*(p-1)/p + dx
	}

	adxVal := 0.0
	if h.count > h.period+1 {
		adxVal = h.rmaADX
	}

	return Output{Values: map[string]float64{
		"adx":     adxVal,
		"diPlus":  diPlus,
		"diMinus": diMinus,
	}}
}

func init() {
	Register("adx", func(params map[string]interface{}) (Handler, error) {
		period := 14
		if v, ok := intParam(params, "period"); ok {
			period = v
		}
		return newADXHandler(period), nil
	})
}
