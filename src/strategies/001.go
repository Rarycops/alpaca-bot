package strategy

import (
	"alpaca-bot/src/data"
	"math"
	"sync"
)

const (
	// atrMinPct is the minimum ATR/price ratio to consider the market
	// trending enough to enter. Below this = sideways, skip buy.
	atrMinPct = 0.25 // %

	// the minimum diference between upper wick and lower wick for the trade to enter
	upperWickDiff = 0.20

	// the minimum strength to enter in the trade
	minStrength = 0.25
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

// S001 buys on a bullish HA bar with no lower wick, only when ATR confirms
// the market is trending AND the Alligator is bullish (Lips > Teeth > Jaw).
// Sells on bearish exhaustion, dominant lower wick rejection, or when the
// Alligator turns bearish while in position.
type S001 struct {
	mu        sync.Mutex
	base      BaseStrategy
	alligator *data.Alligator
}

func NewS001(alligator *data.Alligator) *S001 {
	return &S001{
		base:      NewBaseStrategy(),
		alligator: alligator,
	}
}

func (s *S001) Evaluate(pair data.BarPair) Signal {
	s.mu.Lock()
	defer s.mu.Unlock()

	sym := pair.HA.Symbol
	ha := pair.HA
	av := s.alligator.Compute(pair.Raw)

	if !s.base.inPosition[sym] {
		// Entry: require bullish Alligator in addition to existing conditions.
		if av.Signal() == data.AlligatorBullish &&
			ha.Bullish &&
			upperWickDominant(ha, upperWickDiff) &&
			ha.Strength > minStrength &&
			isTrending(pair) {
			s.base.SetPosition(sym, true)
			return SignalBuy
		}
		return SignalNone
	}

	// Exit: original bar-based conditions OR Alligator turns bearish.
	if exitCondition(ha) || av.Signal() == data.AlligatorBearish {
		s.base.SetPosition(sym, false)
		return SignalSell
	}

	return SignalNone
}

// upperWickDominant returns true if the upper wick is at least (1+minRatio)x the lower wick.
// e.g. minRatio=0.40 → upper wick must be ≥ 40% larger than lower wick.
func upperWickDominant(ha data.HABar, minRatio float64) bool {
	bodyTop := math.Max(ha.Open, ha.Close)
	bodyBot := math.Min(ha.Open, ha.Close)

	upper := ha.High - bodyTop
	lower := bodyBot - ha.Low

	// If there's no lower wick, upper is always dominant (avoid div/0).
	if lower <= 0 {
		return upper > 0
	}

	return upper >= lower*(1+minRatio)
}

func (s *S001) InPosition(sym string) bool {
	return s.base.InPosition(sym)
}
