package strategy

import (
	"alpaca-bot/src/data"
	"sync"
)

const (
	// atrMinPct is the minimum ATR/price ratio to consider the market
	// trending enough to enter. Below this = sideways, skip buy.
	atrMinPct = 0.10 // %
)

// isTrending returns true if ATR is large enough relative to price
// to suggest directional movement rather than sideways chop.
func isTrending(pair data.BarPair) bool {
	if pair.ATR == 0 {
		return false // still in warm-up, never buy
	}
	if pair.Raw.Close <= 0 {
		return false
	}
	return (pair.ATR/pair.Raw.Close)*100 >= atrMinPct
}

// exitCondition returns true if the bar is a valid sell signal.
func exitCondition(ha data.HABar) bool {
	if !ha.Bullish && ha.NoUpper {
		return true
	}
	totalRange := ha.High - ha.Low
	if totalRange < 1e-9 {
		return false
	}
	bodyLow := mathMin(ha.Open, ha.Close)
	lowerWick := bodyLow - ha.Low
	return lowerWick/totalRange >= 0.45
}

func mathMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// S001 buys on a bullish HA bar with no lower wick, only when ATR
// confirms the market is trending. Sells on bearish exhaustion or
// dominant lower wick rejection.
type S001 struct {
	mu   sync.Mutex
	base BaseStrategy
}

func NewS001() *S001 {
	return &S001{base: NewBaseStrategy()}
}

func (s *S001) Evaluate(pair data.BarPair) Signal {
	s.mu.Lock()
	defer s.mu.Unlock()

	sym := pair.HA.Symbol
	ha := pair.HA

	if !s.base.inPosition[sym] {
		// if ha.Bullish && ha.NoLower && isTrending(pair) {
		if ha.Bullish && !ha.NoUpper && isTrending(pair) {
			s.base.SetPosition(sym, true)
			return SignalBuy
		}
		return SignalNone
	}

	if exitCondition(ha) {
		s.base.SetPosition(sym, false)
		return SignalSell
	}

	return SignalNone
}

func (s *S001) InPosition(sym string) bool {
	return s.base.InPosition(sym)
}
