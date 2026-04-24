package backtest

import (
	"alpaca-bot/src/data"
	"math"
)

// rsiMRStrategy is an RSI-based mean-reversion strategy.
//
// Logic:
//   - EnterLong  when RSI crosses UP through oversoldLevel (default 30)
//     AND price is above the trend EMA (if trendLen > 0)
//   - EnterShort when RSI crosses DOWN through overboughtLevel (default 70)
//     AND price is below the trend EMA (if allowShort)
//   - Exit: ATR stop-loss (required — mean-reversion needs a stop) OR
//     RSI returns to neutral zone (exitRSI, default 50)
//
// Key insight: mean-reversion works best when:
//  1. There is a broader trend (trade only in the trend's direction)
//  2. Entries are timed at extreme readings (RSI < 30 in an uptrend)
//  3. Stops are tight (1–2 ATR) to cut losers quickly
//
// Params:
//
//	rsiPeriod      — RSI period (default 14)
//	oversold       — RSI level for long entry (default 30)
//	overbought     — RSI level for short entry (default 70)
//	exitRSI        — RSI level that triggers exit (default 50)
//	trendLen       — EMA period for trend filter (default 200, 0 = off)
//	atrPeriod      — ATR period (default 14)
//	stopATRMult    — stop distance in ATR (default 1.5)
//	riskPct        — % equity to risk per trade (0 = all-in)
//	allowShort     — trade short side (default false)
type rsiMRStrategy struct {
	rsiPeriod   int
	oversold    float64
	overbought  float64
	exitRSI     float64
	trendLen    int
	atrPeriod   int
	stopATRMult float64
	riskPct     float64
	allowShort  bool

	// RSI state (Wilder smoothing)
	prevClose  float64
	avgGain    float64
	avgLoss    float64
	rsiCount   int
	prevRSI    float64
	currentRSI float64

	// Trend EMA state
	trendEMA  float64
	trendInit bool

	// ATR state
	atrPrevClose float64
	rmaATR       float64
	atrCount     int

	barCount int
}

func newRSIMRStrategy(rsiPeriod int, oversold, overbought, exitRSI float64, trendLen, atrPeriod int, stopATRMult, riskPct float64, allowShort bool) *rsiMRStrategy {
	if rsiPeriod <= 0 {
		rsiPeriod = 14
	}
	if oversold <= 0 {
		oversold = 30
	}
	if overbought <= 0 {
		overbought = 70
	}
	if exitRSI <= 0 {
		exitRSI = 50
	}
	if atrPeriod <= 0 {
		atrPeriod = 14
	}
	if stopATRMult <= 0 {
		stopATRMult = 1.5
	}
	return &rsiMRStrategy{
		rsiPeriod:   rsiPeriod,
		oversold:    oversold,
		overbought:  overbought,
		exitRSI:     exitRSI,
		trendLen:    trendLen,
		atrPeriod:   atrPeriod,
		stopATRMult: stopATRMult,
		riskPct:     riskPct,
		allowShort:  allowShort,
	}
}

func (s *rsiMRStrategy) Name() string { return "rsi-mr" }

func (s *rsiMRStrategy) Reset() {
	*s = *newRSIMRStrategy(
		s.rsiPeriod, s.oversold, s.overbought, s.exitRSI,
		s.trendLen, s.atrPeriod, s.stopATRMult, s.riskPct, s.allowShort,
	)
}

func (s *rsiMRStrategy) computeRSI(close float64) float64 {
	if s.rsiCount == 0 {
		s.prevClose = close
		s.rsiCount++
		return 50
	}
	change := close - s.prevClose
	s.prevClose = close
	gain, loss := 0.0, 0.0
	if change > 0 {
		gain = change
	} else {
		loss = -change
	}
	p := float64(s.rsiPeriod)
	s.rsiCount++
	if s.rsiCount <= s.rsiPeriod {
		// SMA seed phase
		s.avgGain += gain / p
		s.avgLoss += loss / p
		if s.rsiCount < s.rsiPeriod {
			return 50
		}
	} else {
		// Wilder smoothing
		s.avgGain = (s.avgGain*(p-1) + gain) / p
		s.avgLoss = (s.avgLoss*(p-1) + loss) / p
	}
	if s.avgLoss == 0 {
		return 100
	}
	rs := s.avgGain / s.avgLoss
	return 100 - 100/(1+rs)
}

func (s *rsiMRStrategy) computeATR(bar data.Bar) float64 {
	p := float64(s.atrPeriod)
	var tr float64
	if s.atrCount == 0 {
		tr = bar.High - bar.Low
	} else {
		tr = math.Max(bar.High-bar.Low,
			math.Max(math.Abs(bar.High-s.atrPrevClose),
				math.Abs(bar.Low-s.atrPrevClose)))
	}
	s.atrPrevClose = bar.Close
	s.atrCount++
	if s.atrCount == 1 {
		s.rmaATR = tr
	} else {
		s.rmaATR = s.rmaATR*(p-1)/p + tr/p
	}
	return s.rmaATR
}

func (s *rsiMRStrategy) Next(bar data.Bar) Order {
	atrVal := s.computeATR(bar)
	rsi := s.computeRSI(bar.Close)

	if s.trendLen > 0 {
		if !s.trendInit {
			s.trendEMA = bar.Close
			s.trendInit = true
		} else {
			k := 2.0 / float64(s.trendLen+1)
			s.trendEMA = s.trendEMA*(1-k) + bar.Close*k
		}
	}

	s.barCount++
	warmup := s.rsiPeriod + s.atrPeriod + 5
	if s.barCount < warmup {
		s.prevRSI = rsi
		return Order{Signal: Hold}
	}

	// RSI crossover detection
	crossedAboveOversold := s.prevRSI < s.oversold && rsi >= s.oversold
	crossedBelowOverbought := s.prevRSI > s.overbought && rsi <= s.overbought
	crossedAboveExitRSI := s.prevRSI < s.exitRSI && rsi >= s.exitRSI
	crossedBelowExitRSI := s.prevRSI > s.exitRSI && rsi <= s.exitRSI

	trendUp := s.trendLen <= 0 || bar.Close > s.trendEMA
	trendDown := s.trendLen <= 0 || bar.Close < s.trendEMA

	buildOrder := func(sig Signal, isLong bool) Order {
		o := Order{Signal: sig}
		if s.stopATRMult > 0 && atrVal > 0 {
			if isLong {
				o.StopPrice = bar.Close - s.stopATRMult*atrVal
				if o.StopPrice < 0 {
					o.StopPrice = 0
				}
			} else {
				o.StopPrice = bar.Close + s.stopATRMult*atrVal
			}
			if s.riskPct > 0 {
				var stopDist float64
				if isLong {
					stopDist = (bar.Close - o.StopPrice) / bar.Close
				} else {
					stopDist = (o.StopPrice - bar.Close) / bar.Close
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

	defer func() { s.prevRSI = rsi }()

	if crossedAboveOversold && trendUp {
		return buildOrder(EnterLong, true)
	}
	if crossedBelowOverbought && s.allowShort && trendDown {
		return buildOrder(EnterShort, false)
	}
	// RSI-based exits (in addition to stop-loss in engine)
	if crossedAboveExitRSI {
		return Order{Signal: ExitShort}
	}
	if crossedBelowExitRSI {
		return Order{Signal: ExitLong}
	}
	return Order{Signal: Hold}
}

func init() {
	RegisterStrategy("rsi-mr", func(params map[string]interface{}) Strategy {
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
		return newRSIMRStrategy(
			getInt("rsiPeriod", 14),
			getFloat("oversold", 30),
			getFloat("overbought", 70),
			getFloat("exitRSI", 50),
			getInt("trendLen", 200),
			getInt("atrPeriod", 14),
			getFloat("stopATRMult", 1.5),
			getFloat("riskPct", 0),
			getBool("allowShort", false),
		)
	})
}
