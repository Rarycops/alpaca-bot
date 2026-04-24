package backtest

import (
	"alpaca-bot/src/data"
	"math"
)

// dualMAStrategy is a classic dual Exponential Moving Average crossover.
//
// Rules:
//   - EnterLong  when fastEMA crosses above slowEMA  (and price > trendEMA if enabled)
//   - EnterShort when fastEMA crosses below slowEMA  (only if allowShort)
//   - Exit via stop-loss (ATR-based) or opposite crossover
//
// Params:
//
//	fast        — fast EMA period  (default 20)
//	slow        — slow EMA period  (default 50)
//	trend       — long-term trend EMA period (default 200, 0 = off)
//	stopATRMult — stop-loss distance in ATR multiples (default 0 = off)
//	atrPeriod   — ATR period for stop / sizing (default 14)
//	riskPct     — % equity to risk per trade (needs stopATRMult > 0, 0 = all-in)
//	allowShort  — trade short side (default false)
type dualMAStrategy struct {
	fast, slow, trend int
	stopATRMult       float64
	atrPeriod         int
	riskPct           float64
	allowShort        bool

	// EMA state
	fastEMA, slowEMA, trendEMA float64
	fastInit, slowInit         bool
	trendInit                  bool

	// ATR state (Wilder)
	prevClose float64
	rmaATR    float64
	atrCount  int

	prevFastAbove bool // was fastEMA > slowEMA on previous bar?
	barCount      int
}

func newDualMAStrategy(fast, slow, trend, atrPeriod int, stopATRMult, riskPct float64, allowShort bool) *dualMAStrategy {
	if fast <= 0 {
		fast = 20
	}
	if slow <= 0 {
		slow = 50
	}
	if slow <= fast {
		slow = fast * 2
	}
	if atrPeriod <= 0 {
		atrPeriod = 14
	}
	return &dualMAStrategy{
		fast:        fast,
		slow:        slow,
		trend:       trend,
		stopATRMult: stopATRMult,
		atrPeriod:   atrPeriod,
		riskPct:     riskPct,
		allowShort:  allowShort,
	}
}

func (s *dualMAStrategy) Name() string { return "dual-ma" }

func (s *dualMAStrategy) Reset() {
	*s = *newDualMAStrategy(s.fast, s.slow, s.trend, s.atrPeriod, s.stopATRMult, s.riskPct, s.allowShort)
}

func (s *dualMAStrategy) updateEMA(prev float64, price float64, period int, initialized bool) (float64, bool) {
	if !initialized {
		return price, true
	}
	k := 2.0 / float64(period+1)
	return prev*(1-k) + price*k, true
}

func (s *dualMAStrategy) computeATR(bar data.Bar) float64 {
	p := float64(s.atrPeriod)
	var tr float64
	if s.atrCount == 0 {
		tr = bar.High - bar.Low
	} else {
		tr = math.Max(bar.High-bar.Low,
			math.Max(math.Abs(bar.High-s.prevClose),
				math.Abs(bar.Low-s.prevClose)))
	}
	s.prevClose = bar.Close
	s.atrCount++
	if s.atrCount == 1 {
		s.rmaATR = tr
	} else {
		s.rmaATR = s.rmaATR*(p-1)/p + tr/p
	}
	return s.rmaATR
}

func (s *dualMAStrategy) Next(bar data.Bar) Order {
	atrVal := s.computeATR(bar)
	price := bar.Close

	s.fastEMA, s.fastInit = s.updateEMA(s.fastEMA, price, s.fast, s.fastInit)
	s.slowEMA, s.slowInit = s.updateEMA(s.slowEMA, price, s.slow, s.slowInit)
	if s.trend > 0 {
		s.trendEMA, s.trendInit = s.updateEMA(s.trendEMA, price, s.trend, s.trendInit)
	}
	s.barCount++

	// Need at least slow+1 bars before acting
	if s.barCount <= s.slow+1 {
		s.prevFastAbove = s.fastEMA > s.slowEMA
		return Order{Signal: Hold}
	}

	fastAbove := s.fastEMA > s.slowEMA
	crossedUp := fastAbove && !s.prevFastAbove
	crossedDown := !fastAbove && s.prevFastAbove
	s.prevFastAbove = fastAbove

	// Trend filter: only long when price is above the long-term EMA
	trendUp := s.trend <= 0 || price > s.trendEMA
	trendDown := s.trend <= 0 || price < s.trendEMA

	buildOrder := func(sig Signal, isLong bool) Order {
		o := Order{Signal: sig}
		if s.stopATRMult > 0 && atrVal > 0 {
			if isLong {
				o.StopPrice = price - s.stopATRMult*atrVal
				if o.StopPrice < 0 {
					o.StopPrice = 0
				}
			} else {
				o.StopPrice = price + s.stopATRMult*atrVal
			}
			if s.riskPct > 0 {
				var stopDist float64
				if isLong {
					stopDist = (price - o.StopPrice) / price
				} else {
					stopDist = (o.StopPrice - price) / price
				}
				if stopDist > 0 {
					o.SizeFrac = (s.riskPct / 100.0) / stopDist
					if o.SizeFrac > 1 {
						o.SizeFrac = 1
					}
				}
			}
		}
		return o
	}

	if crossedUp && trendUp {
		return buildOrder(EnterLong, true)
	}
	if crossedDown {
		if s.allowShort && trendDown {
			return buildOrder(EnterShort, false)
		}
		return Order{Signal: ExitLong}
	}
	return Order{Signal: Hold}
}

func init() {
	RegisterStrategy("dual-ma", func(params map[string]interface{}) Strategy {
		getInt := func(k string, def int) int {
			if v, ok := params[k].(int); ok {
				return v
			}
			if v, ok := params[k].(float64); ok {
				return int(v)
			}
			return def
		}
		getFloat := func(k string, def float64) float64 {
			if v, ok := params[k].(float64); ok {
				return v
			}
			return def
		}
		getBool := func(k string, def bool) bool {
			if v, ok := params[k].(bool); ok {
				return v
			}
			return def
		}
		return newDualMAStrategy(
			getInt("fast", 20),
			getInt("slow", 50),
			getInt("trend", 200),
			getInt("atrPeriod", 14),
			getFloat("stopATRMult", 0),
			getFloat("riskPct", 0),
			getBool("allowShort", false),
		)
	})
}
