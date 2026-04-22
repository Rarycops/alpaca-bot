package data

import (
	"math"
	"sync"
)

// ATR computes Wilder's Average True Range per symbol.
// Returns 0 until the warm-up period (period bars) is complete.
type ATR struct {
	mu     sync.Mutex
	period int
	prev   map[string]float64 // previous close per symbol
	atr    map[string]float64 // current smoothed ATR per symbol
	count  map[string]int     // bars seen per symbol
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
func (a *ATR) Compute(b Bar) float64 {
	a.mu.Lock()
	defer a.mu.Unlock()

	sym := b.Symbol
	n := float64(a.period)

	// True range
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
		// Warm-up: accumulate running mean (will become seed for Wilder)
		a.atr[sym] += (tr - a.atr[sym]) / float64(count)
		return 0
	case count == a.period:
		// Seed: finalise the simple average over exactly `period` bars
		a.atr[sym] += (tr - a.atr[sym]) / float64(count)
		return a.atr[sym]
	default:
		// Wilder smoothing: ATR = (prev * (n-1) + tr) / n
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
