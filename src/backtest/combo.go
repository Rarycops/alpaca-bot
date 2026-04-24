package backtest

import (
	"alpaca-bot/src/data"
	"alpaca-bot/src/indicator"
	"math"
)

// comboStrategy combines Supertrend + Dual-EMA + RSI entry gate.
//
// The core problem with individual strategies:
//   - Supertrend alone: good on big trends, but whipsaws on choppy markets (slow exit)
//   - Dual-MA alone: misses early trend moves, many false crosses on noisy TFs
//   - RSI alone: rarely triggers on trending assets
//
// Combination rules:
//
//	EnterLong  : supertrend trend = Bull  AND  fastEMA > slowEMA  AND  RSI < rsiMaxEntry
//	             (all three must agree; RSI gate prevents buying at peaks)
//
//	ExitLong   : supertrend trend turns Bear  OR  fastEMA crosses below slowEMA
//	             (exit on EITHER signal → faster exits, smaller drawdowns)
//
//	EnterShort : (allowShort) same logic inverted
//	ExitShort  : supertrend turns Bull  OR  fastEMA crosses above slowEMA
//
// ATR stop-loss and risk-based position sizing are applied on every entry.
//
// Params:
//
//	stPeriod      — supertrend ATR period        (default 10)
//	stMult        — supertrend multiplier         (default 3.0)
//	fast          — fast EMA period               (default 20)
//	slow          — slow EMA period               (default 50)
//	trendLen      — long-term EMA trend filter    (default 200, 0=off)
//	rsiPeriod     — RSI period                    (default 14)
//	rsiMaxEntry   — max RSI for long entry        (default 65; skip if overbought)
//	stopATRMult   — ATR stop-loss distance        (default 2.0)
//	riskPct       — % equity to risk per trade   (default 0 = all-in)
//	allowShort    — trade short side              (default false)
type comboStrategy struct {
	stPeriod    int
	stMult      float64
	fast, slow  int
	trendLen    int
	rsiPeriod   int
	rsiMaxEntry float64
	stopATRMult float64
	riskPct     float64
	allowShort  bool

	// ── Supertrend state (matches supertrend.go, on HA bars) ──
	ha        *indicator.HeikinAshi
	trBuf     []float64
	prevHAClose float64
	prevUp    float64
	prevDn    float64
	stTrend   int // current: +1 bull, -1 bear
	stBarCnt  int

	// ── ATR for stop/sizing (raw bars, Wilder) ──
	atrPrevClose float64
	rmaATR       float64
	atrCnt       int

	// ── Dual-MA state ──
	fastEMA  float64
	slowEMA  float64
	trendEMA float64
	maBarCnt int

	// ── RSI state ──
	rsiPrevClose float64
	avgGain      float64
	avgLoss      float64
	rsiCnt       int
	lastRSI      float64

	// ── Combo state ──
	prevBull bool // was both-agree-bull on previous bar?
	prevBear bool
}

func newComboStrategy(
	stPeriod int, stMult float64,
	fast, slow, trendLen int,
	rsiPeriod int, rsiMaxEntry float64,
	stopATRMult, riskPct float64,
	allowShort bool,
) *comboStrategy {
	if stPeriod <= 0 {
		stPeriod = 10
	}
	if stMult <= 0 {
		stMult = 3.0
	}
	if fast <= 0 {
		fast = 20
	}
	if slow <= fast {
		slow = fast * 2
	}
	if rsiPeriod <= 0 {
		rsiPeriod = 14
	}
	if rsiMaxEntry <= 0 {
		rsiMaxEntry = 65
	}
	if stopATRMult <= 0 {
		stopATRMult = 2.0
	}
	return &comboStrategy{
		stPeriod:    stPeriod,
		stMult:      stMult,
		fast:        fast,
		slow:        slow,
		trendLen:    trendLen,
		rsiPeriod:   rsiPeriod,
		rsiMaxEntry: rsiMaxEntry,
		stopATRMult: stopATRMult,
		riskPct:     riskPct,
		allowShort:  allowShort,
		ha:          indicator.NewHeikinAshi(nil),
		stTrend:     1,
	}
}

func (s *comboStrategy) Name() string { return "combo" }

func (s *comboStrategy) Reset() {
	*s = *newComboStrategy(
		s.stPeriod, s.stMult,
		s.fast, s.slow, s.trendLen,
		s.rsiPeriod, s.rsiMaxEntry,
		s.stopATRMult, s.riskPct,
		s.allowShort,
	)
}

// updateSupertrend runs the Supertrend on the HA bar, returns current trend (+1/-1).
func (s *comboStrategy) updateSupertrend(bar data.Bar) int {
	pair := s.ha.Compute(bar)
	b := pair.HA

	tr := b.High - b.Low
	if s.stBarCnt > 0 {
		tr = math.Max(b.High-b.Low,
			math.Max(math.Abs(b.High-s.prevHAClose),
				math.Abs(b.Low-s.prevHAClose)))
	}
	// SMA ATR (Pine default)
	s.trBuf = append(s.trBuf, tr)
	if len(s.trBuf) > s.stPeriod {
		s.trBuf = s.trBuf[1:]
	}
	var sum float64
	for _, v := range s.trBuf {
		sum += v
	}
	atr := sum / float64(len(s.trBuf))
	s.stBarCnt++

	src := (b.High + b.Low) / 2.0
	upRaw := src - s.stMult*atr
	dnRaw := src + s.stMult*atr
	up, dn := upRaw, dnRaw
	if s.stBarCnt > 1 {
		if s.prevHAClose > s.prevUp {
			up = math.Max(upRaw, s.prevUp)
		}
		if s.prevHAClose < s.prevDn {
			dn = math.Min(dnRaw, s.prevDn)
		}
	}
	trend := s.stTrend
	if s.stBarCnt > 1 {
		switch {
		case s.stTrend == -1 && b.Close > s.prevDn:
			trend = 1
		case s.stTrend == 1 && b.Close < s.prevUp:
			trend = -1
		}
	}
	s.prevHAClose = b.Close
	s.prevUp = up
	s.prevDn = dn
	s.stTrend = trend
	return trend
}

// updateEMAs updates fast/slow/trend EMAs on the raw bar close, returns fastAboveSlow.
func (s *comboStrategy) updateEMAs(price float64) bool {
	emaUpdate := func(prev, val float64, period int, init bool) (float64, bool) {
		if !init {
			return val, true
		}
		k := 2.0 / float64(period+1)
		return prev*(1-k) + val*k, true
	}
	var fi, si, ti bool
	s.fastEMA, fi = emaUpdate(s.fastEMA, price, s.fast, s.maBarCnt > 0)
	s.slowEMA, si = emaUpdate(s.slowEMA, price, s.slow, s.maBarCnt > 0)
	_ = fi
	_ = si
	if s.trendLen > 0 {
		s.trendEMA, ti = emaUpdate(s.trendEMA, price, s.trendLen, s.maBarCnt > 0)
		_ = ti
	}
	s.maBarCnt++
	return s.fastEMA > s.slowEMA
}

// updateRSI returns current RSI value.
func (s *comboStrategy) updateRSI(close float64) float64 {
	if s.rsiCnt == 0 {
		s.rsiPrevClose = close
		s.rsiCnt++
		s.lastRSI = 50
		return 50
	}
	change := close - s.rsiPrevClose
	s.rsiPrevClose = close
	gain, loss := 0.0, 0.0
	if change > 0 {
		gain = change
	} else {
		loss = -change
	}
	p := float64(s.rsiPeriod)
	s.rsiCnt++
	if s.rsiCnt <= s.rsiPeriod {
		s.avgGain += gain / p
		s.avgLoss += loss / p
		if s.rsiCnt < s.rsiPeriod {
			s.lastRSI = 50
			return 50
		}
	} else {
		s.avgGain = (s.avgGain*(p-1) + gain) / p
		s.avgLoss = (s.avgLoss*(p-1) + loss) / p
	}
	if s.avgLoss == 0 {
		s.lastRSI = 100
		return 100
	}
	rs := s.avgGain / s.avgLoss
	s.lastRSI = 100 - 100/(1+rs)
	return s.lastRSI
}

// updateATR returns Wilder ATR on raw bars for stop/sizing.
func (s *comboStrategy) updateATR(bar data.Bar) float64 {
	p := float64(s.stPeriod)
	var tr float64
	if s.atrCnt == 0 {
		tr = bar.High - bar.Low
	} else {
		tr = math.Max(bar.High-bar.Low,
			math.Max(math.Abs(bar.High-s.atrPrevClose),
				math.Abs(bar.Low-s.atrPrevClose)))
	}
	s.atrPrevClose = bar.Close
	s.atrCnt++
	if s.atrCnt == 1 {
		s.rmaATR = tr
	} else {
		s.rmaATR = s.rmaATR*(p-1)/p + tr/p
	}
	return s.rmaATR
}

func (s *comboStrategy) Next(bar data.Bar) Order {
	stTrend := s.updateSupertrend(bar)
	fastAboveSlow := s.updateEMAs(bar.Close)
	rsi := s.updateRSI(bar.Close)
	atr := s.updateATR(bar)

	// Trend filter: only trade in the direction of the long-term EMA
	trendUp := s.trendLen <= 0 || bar.Close > s.trendEMA
	trendDown := s.trendLen <= 0 || bar.Close < s.trendEMA

	// Combo agreement states
	currentBull := stTrend == 1 && fastAboveSlow && trendUp
	currentBear := stTrend == -1 && !fastAboveSlow && trendDown

	// RSI gate: only enter when not overbought/oversold
	rsiLongOK := rsi < s.rsiMaxEntry
	rsiShortOK := rsi > (100 - s.rsiMaxEntry)

	// Warm-up: need enough bars for all components
	warmup := s.stPeriod + s.slow + s.rsiPeriod + 5
	if s.maBarCnt < warmup {
		s.prevBull = currentBull
		s.prevBear = currentBear
		return Order{Signal: Hold}
	}

	crossedIntoBull := currentBull && !s.prevBull
	crossedIntoBear := currentBear && !s.prevBear
	leftBull := !currentBull && s.prevBull
	leftBear := !currentBear && s.prevBear

	s.prevBull = currentBull
	s.prevBear = currentBear

	buildOrder := func(sig Signal, isLong bool) Order {
		o := Order{Signal: sig}
		if s.stopATRMult > 0 && atr > 0 {
			if isLong {
				o.StopPrice = bar.Close - s.stopATRMult*atr
				if o.StopPrice < 0 {
					o.StopPrice = 0
				}
			} else {
				o.StopPrice = bar.Close + s.stopATRMult*atr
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

	// ── Entries ────────────────────────────────────────────────────────
	if crossedIntoBull && rsiLongOK {
		if s.allowShort {
			// Entering bull from bear = reverse short→long
			return buildOrder(EnterLong, true)
		}
		return buildOrder(EnterLong, true)
	}
	if crossedIntoBear && s.allowShort && rsiShortOK {
		return buildOrder(EnterShort, false)
	}

	// ── Exits: triggered when consensus breaks (either leg fails) ──────
	// "leftBull" = was bull, now not (supertrend OR EMA flipped bearish)
	if leftBull {
		if s.allowShort && currentBear {
			return buildOrder(EnterShort, false)
		}
		return Order{Signal: ExitLong}
	}
	if leftBear && s.allowShort {
		if currentBull {
			return buildOrder(EnterLong, true)
		}
		return Order{Signal: ExitShort}
	}

	return Order{Signal: Hold}
}

func init() {
	RegisterStrategy("combo", func(params map[string]interface{}) Strategy {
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
		return newComboStrategy(
			getInt("stPeriod", 10),
			getFloat("stMult", 3.0),
			getInt("fast", 20),
			getInt("slow", 50),
			getInt("trendLen", 200),
			getInt("rsiPeriod", 14),
			getFloat("rsiMaxEntry", 65),
			getFloat("stopATRMult", 2.0),
			getFloat("riskPct", 0),
			getBool("allowShort", false),
		)
	})
}
