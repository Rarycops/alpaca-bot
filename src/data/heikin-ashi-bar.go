package data

import (
	"math"
	"sync"
	"time"
)

// HABar is a fully computed Heikin-Ashi bar.
type HABar struct {
	Symbol   string
	Time     time.Time
	Open     float64
	High     float64
	Low      float64
	Close    float64
	Volume   float64
	Bullish  bool    // HA close > HA open
	NoLower  bool    // no lower wick: HA low == min(HA open, HA close)
	NoUpper  bool    // no upper wick: HA high == max(HA open, HA close)
	Strength float64 // body / total range [0,1]
}

// BarPair bundles the raw bar with its HA equivalent and current ATR.
type BarPair struct {
	Raw Bar
	HA  HABar
	ATR float64 // from injected *ATR; 0 during warm-up
}

// HeikinAshi computes HA bars incrementally per symbol.
// Pass a *ATR (or nil to skip ATR) at construction.
type HeikinAshi struct {
	mu     sync.Mutex
	prevHA map[string]HABar
	atr    *ATR // optional; may be nil
}

func NewHeikinAshi(atr *ATR) *HeikinAshi {
	return &HeikinAshi{
		prevHA: make(map[string]HABar),
		atr:    atr,
	}
}

// Compute converts a raw Bar into a BarPair.
func (ha *HeikinAshi) Compute(b Bar) BarPair {
	ha.mu.Lock()
	defer ha.mu.Unlock()

	// HA close = average of raw OHLC
	haClose := (b.Open + b.High + b.Low + b.Close) / 4.0

	// HA open = midpoint of previous HA candle (or current raw midpoint on first bar)
	var haOpen float64
	if prev, ok := ha.prevHA[b.Symbol]; ok {
		haOpen = (prev.Open + prev.Close) / 2.0
	} else {
		haOpen = (b.Open + b.Close) / 2.0
	}

	haHigh := math.Max(b.High, math.Max(haOpen, haClose))
	haLow := math.Min(b.Low, math.Min(haOpen, haClose))

	bodyLow := math.Min(haOpen, haClose)
	bodyHigh := math.Max(haOpen, haClose)

	totalRange := haHigh - haLow
	var strength float64
	if totalRange > 0 {
		strength = (bodyHigh - bodyLow) / totalRange
	}

	const eps = 1e-9
	bar := HABar{
		Symbol:   b.Symbol,
		Time:     b.Time,
		Open:     haOpen,
		High:     haHigh,
		Low:      haLow,
		Close:    haClose,
		Volume:   b.Volume,
		Bullish:  haClose > haOpen,
		NoLower:  math.Abs(haLow-bodyLow) < eps,
		NoUpper:  math.Abs(haHigh-bodyHigh) < eps,
		Strength: strength,
	}
	ha.prevHA[b.Symbol] = bar

	// ATR is computed on raw OHLC — HA prices would distort true range
	var atrVal float64
	if ha.atr != nil {
		atrVal = ha.atr.Compute(b)
	}

	return BarPair{Raw: b, HA: bar, ATR: atrVal}
}
