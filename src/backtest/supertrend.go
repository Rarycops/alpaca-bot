package backtest

import (
	"alpaca-bot/src/data"
	"alpaca-bot/src/indicator"
	"math"
)

// supertrendStrategy ports the KivancOzbilgic Supertrend indicator with
// risk-management extensions:
//
//   - EMA trend filter (optional)
//   - Cooldown after losing trade (optional)
//   - ADX regime filter (optional): suppress entries when market is ranging
//   - ATR-based stop loss (optional): cap per-trade loss
//   - ATR-based position sizing (optional): risk a fixed % of equity
//   - Short-side trading (optional): flip on downtrend instead of just exiting
type supertrendStrategy struct {
	// Core params
	period     int
	multiplier float64
	useWilder  bool

	// Filter params
	maLen    int     // EMA trend filter. 0 = off
	cooldown int     // bars to wait after a loss. 0 = off
	adxLen   int     // ADX period. <=0 = off
	minADX   float64 // minimum ADX required to enter. 0 = off

	// Risk-management params
	stopATRMult float64 // stop-loss distance in ATR units. 0 = no stop
	riskPct     float64 // % of equity to risk per trade (used only if stopATRMult>0). 0 = all-in
	allowShort  bool    // if true, flip short on downtrend

	// ── Supertrend state ──
	ha        *indicator.HeikinAshi
	barCount  int
	prevClose float64
	rmaATR    float64
	trBuf     []float64
	prevUp    float64
	prevDn    float64
	prevTrend int
	lastATR   float64 // last computed ATR (on raw bar)

	// EMA state
	ema     float64
	emaInit bool

	// ADX state (Wilder) — computed on raw bars
	adxPrevHigh  float64
	adxPrevLow   float64
	adxPrevClose float64
	adxCount     int
	adxRmaTR     float64
	adxRmaDMP    float64
	adxRmaDMM    float64
	adxRmaDX     float64
	adxDXCount   int
	lastADX      float64

	// Cooldown / position tracking
	cooldownLeft int
	entryClose   float64
	inPosition   bool
}

func newSupertrendStrategy(
	period int,
	multiplier float64,
	useWilder bool,
	maLen, cooldown, adxLen int,
	minADX, stopATRMult, riskPct float64,
	allowShort bool,
) *supertrendStrategy {
	if period <= 0 {
		period = 10
	}
	if multiplier <= 0 {
		multiplier = 3.0
	}
	if maLen < 0 {
		maLen = 0
	}
	if cooldown < 0 {
		cooldown = 0
	}
	if adxLen < 0 {
		adxLen = 0
	}
	if minADX < 0 {
		minADX = 0
	}
	if stopATRMult < 0 {
		stopATRMult = 0
	}
	if riskPct < 0 {
		riskPct = 0
	}
	return &supertrendStrategy{
		period:      period,
		multiplier:  multiplier,
		useWilder:   useWilder,
		maLen:       maLen,
		cooldown:    cooldown,
		adxLen:      adxLen,
		minADX:      minADX,
		stopATRMult: stopATRMult,
		riskPct:     riskPct,
		allowShort:  allowShort,
		ha:          indicator.NewHeikinAshi(nil),
		prevTrend:   1,
	}
}

func (s *supertrendStrategy) Name() string { return "supertrend" }

func (s *supertrendStrategy) Reset() {
	*s = *newSupertrendStrategy(
		s.period, s.multiplier, s.useWilder,
		s.maLen, s.cooldown, s.adxLen,
		s.minADX, s.stopATRMult, s.riskPct,
		s.allowShort,
	)
}

// updateADX updates ADX state on the raw bar and returns current ADX value
// (0 during warm-up).
func (s *supertrendStrategy) updateADX(bar data.Bar) float64 {
	if s.adxLen <= 0 {
		return 0
	}
	p := float64(s.adxLen)
	if s.adxCount == 0 {
		s.adxPrevHigh = bar.High
		s.adxPrevLow = bar.Low
		s.adxPrevClose = bar.Close
		s.adxCount++
		return 0
	}
	tr := math.Max(bar.High-bar.Low,
		math.Max(math.Abs(bar.High-s.adxPrevClose),
			math.Abs(bar.Low-s.adxPrevClose)))
	upMove := bar.High - s.adxPrevHigh
	dnMove := s.adxPrevLow - bar.Low
	var dmp, dmm float64
	if upMove > dnMove && upMove > 0 {
		dmp = upMove
	}
	if dnMove > upMove && dnMove > 0 {
		dmm = dnMove
	}
	s.adxPrevHigh = bar.High
	s.adxPrevLow = bar.Low
	s.adxPrevClose = bar.Close
	s.adxCount++

	if s.adxCount == 2 {
		s.adxRmaTR = tr
		s.adxRmaDMP = dmp
		s.adxRmaDMM = dmm
	} else {
		// Wilder RMA: new = prev*(p-1)/p + val/p
		s.adxRmaTR = s.adxRmaTR*(p-1)/p + tr/p
		s.adxRmaDMP = s.adxRmaDMP*(p-1)/p + dmp/p
		s.adxRmaDMM = s.adxRmaDMM*(p-1)/p + dmm/p
	}
	var diP, diM, dx float64
	if s.adxRmaTR > 0 {
		diP = 100 * s.adxRmaDMP / s.adxRmaTR
		diM = 100 * s.adxRmaDMM / s.adxRmaTR
	}
	if diP+diM > 0 {
		dx = 100 * math.Abs(diP-diM) / (diP + diM)
	}
	s.adxDXCount++
	if s.adxDXCount == 1 {
		s.adxRmaDX = dx
	} else {
		s.adxRmaDX = s.adxRmaDX*(p-1)/p + dx/p
	}
	if s.adxCount > s.adxLen+1 {
		s.lastADX = s.adxRmaDX
	}
	return s.lastADX
}

func (s *supertrendStrategy) Next(bar data.Bar) Order {
	// Update ADX on raw bars first
	adx := s.updateADX(bar)

	// Convert raw bar to Heikin-Ashi (Pine runs on HA chart mode).
	pair := s.ha.Compute(bar)
	b := pair.HA

	// True Range on HA bar.
	tr := b.High - b.Low
	if s.barCount > 0 {
		tr = math.Max(b.High-b.Low,
			math.Max(math.Abs(b.High-s.prevClose),
				math.Abs(b.Low-s.prevClose)))
	}

	// ATR: SMA of TR (Pine default, changeATR=false).
	p := float64(s.period)
	var atr float64
	if s.useWilder {
		if s.barCount == 0 {
			s.rmaATR = tr
		} else {
			s.rmaATR = s.rmaATR*(p-1)/p + tr/p
		}
		atr = s.rmaATR
	} else {
		s.trBuf = append(s.trBuf, tr)
		if len(s.trBuf) > s.period {
			s.trBuf = s.trBuf[1:]
		}
		var sum float64
		for _, v := range s.trBuf {
			sum += v
		}
		atr = sum / float64(len(s.trBuf))
	}
	s.lastATR = atr
	s.barCount++

	// Supertrend bands using HA hl2.
	src := (b.High + b.Low) / 2.0
	upRaw := src - s.multiplier*atr
	dnRaw := src + s.multiplier*atr
	up, dn := upRaw, dnRaw
	if s.barCount > 1 {
		if s.prevClose > s.prevUp {
			up = math.Max(upRaw, s.prevUp)
		}
		if s.prevClose < s.prevDn {
			dn = math.Min(dnRaw, s.prevDn)
		}
	}

	trend := s.prevTrend
	if s.barCount > 1 {
		switch {
		case s.prevTrend == -1 && b.Close > s.prevDn:
			trend = 1
		case s.prevTrend == 1 && b.Close < s.prevUp:
			trend = -1
		}
	}

	buy := trend == 1 && s.prevTrend == -1
	sell := trend == -1 && s.prevTrend == 1

	// ── EMA trend filter ──────────────────────────────────────────────
	if s.maLen > 0 {
		if !s.emaInit {
			s.ema = bar.Close
			s.emaInit = true
		} else {
			k := 2.0 / (float64(s.maLen) + 1.0)
			s.ema = bar.Close*k + s.ema*(1.0-k)
		}
		if buy && bar.Close < s.ema {
			buy = false
		}
		// For shorts, require price below EMA
		if sell && s.allowShort && bar.Close > s.ema {
			sell = false
		}
	}

	// ── ADX regime filter ─────────────────────────────────────────────
	if s.minADX > 0 && adx < s.minADX {
		buy = false
		if s.allowShort {
			// Note: we still allow closing existing long via sell,
			// but suppress fresh short entries.
		}
	}

	// ── Cooldown ──────────────────────────────────────────────────────
	if s.cooldownLeft > 0 {
		s.cooldownLeft--
		if buy {
			buy = false
		}
	}

	// ── Position & cooldown bookkeeping ───────────────────────────────
	if buy && !s.inPosition {
		s.inPosition = true
		s.entryClose = b.Close
	}
	if sell && s.inPosition {
		s.inPosition = false
		if b.Close < s.entryClose && s.cooldown > 0 {
			s.cooldownLeft = s.cooldown
		}
	}

	s.prevClose = b.Close
	s.prevUp = up
	s.prevDn = dn
	s.prevTrend = trend

	// ── Build Order ────────────────────────────────────────────────────
	// Price used for stop-loss / sizing calcs: bar.Close (actual close, since
	// fill happens at next bar's open — this is an approximation).
	refPrice := bar.Close

	if buy {
		o := Order{Signal: EnterLong}
		if s.stopATRMult > 0 && atr > 0 {
			o.StopPrice = refPrice - s.stopATRMult*atr
			if o.StopPrice < 0 {
				o.StopPrice = 0
			}
			if s.riskPct > 0 && o.StopPrice > 0 {
				stopDist := (refPrice - o.StopPrice) / refPrice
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
	if sell {
		if s.allowShort && (s.minADX == 0 || adx >= s.minADX) {
			o := Order{Signal: EnterShort}
			if s.stopATRMult > 0 && atr > 0 {
				o.StopPrice = refPrice + s.stopATRMult*atr
				if s.riskPct > 0 {
					stopDist := (o.StopPrice - refPrice) / refPrice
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
		return Order{Signal: ExitLong}
	}
	return Order{Signal: Hold}
}

func init() {
	RegisterStrategy("supertrend", func(params map[string]interface{}) Strategy {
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
			if v, ok := params[k].(int); ok {
				return float64(v)
			}
			return def
		}
		getBool := func(k string, def bool) bool {
			if v, ok := params[k].(bool); ok {
				return v
			}
			return def
		}
		return newSupertrendStrategy(
			getInt("period", 10),
			getFloat("multiplier", 3.0),
			getBool("useWilder", false),
			getInt("maLen", 0),
			getInt("cooldown", 0),
			getInt("adxLen", 14),
			getFloat("minADX", 0),
			getFloat("stopATRMult", 0),
			getFloat("riskPct", 0),
			getBool("allowShort", false),
		)
	})
}
