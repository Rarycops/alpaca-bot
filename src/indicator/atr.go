package indicator

import (
	"alpaca-bot/src/data"
	"math"
	"sync"
)

// ATR computes Wilder's Average True Range per symbol.
// Returns 0 until the warm-up period (period bars) is complete.
type ATR struct {
	mu     sync.Mutex
	period int
	prev   map[string]float64
	atr    map[string]float64
	count  map[string]int
}

func NewATR(period int) *ATR {
	if period <= 0 {
		period = 14
	}
	return &ATR{
		period: period,
		prev:   make(map[string]float64),
		atr:    make(map[string]float64),
		count:  make(map[string]int),
	}
}

// Compute ingests a raw Bar and returns the current ATR (0 if still warming up).
func (a *ATR) Compute(b data.Bar) float64 {
	a.mu.Lock()
	defer a.mu.Unlock()

	sym := b.Symbol
	n := float64(a.period)

	tr := b.High - b.Low
	if prevClose, ok := a.prev[sym]; ok {
		tr = math.Max(b.High-b.Low,
			math.Max(math.Abs(b.High-prevClose),
				math.Abs(b.Low-prevClose)))
	}
	a.prev[sym] = b.Close
	a.count[sym]++
	count := a.count[sym]

	switch {
	case count < a.period:
		a.atr[sym] += (tr - a.atr[sym]) / float64(count)
		return 0
	case count == a.period:
		a.atr[sym] += (tr - a.atr[sym]) / float64(count)
		return a.atr[sym]
	default:
		a.atr[sym] = (a.atr[sym]*(n-1) + tr) / n
		return a.atr[sym]
	}
}

// Value returns the last computed ATR for a symbol without recalculating.
func (a *ATR) Value(sym string) float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.atr[sym]
}

// ── Handler interface ───────────────────────────────────────────────────────

type atrHandler struct {
	atr *ATR
}

func (h *atrHandler) Name() string { return "atr" }
func (h *atrHandler) Reset()       { h.atr = NewATR(h.atr.period) }
func (h *atrHandler) Update(b data.Bar) Output {
	val := h.atr.Compute(b)
	return Output{Values: map[string]float64{"atr": val}}
}

func init() {
	Register("atr", func(params map[string]interface{}) (Handler, error) {
		period := 14
		if v, ok := intParam(params, "period"); ok {
			period = v
		}
		return &atrHandler{atr: NewATR(period)}, nil
	})
}
