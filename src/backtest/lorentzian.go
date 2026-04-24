package backtest

import (
	"alpaca-bot/src/data"
	"alpaca-bot/src/indicator"
	"math"
)

// lorentzianStrategy wraps the Lorentzian Classification ML indicator.
// On each bar the indicator emits StartLongTrade / StartShortTrade / End* flags
// which are mapped to backtest.Order signals.
//
// Risk management:
//   - Optional ATR stop-loss (stopATRMult > 0)
//   - Optional fractional position sizing via riskPct
//   - allowShort: if false, short signals are ignored (exits only)
type lorentzianStrategy struct {
	ind         *indicator.Indicator
	stopATRMult float64
	riskPct     float64
	allowShort  bool

	// incremental ATR (Wilder, period=14) on raw bars for stop calc
	atrPeriod int
	prevClose float64
	rmaATR    float64
	atrCount  int
}

func newLorentzianStrategy(cfg indicator.Settings, stopATRMult, riskPct float64, allowShort bool) *lorentzianStrategy {
	return &lorentzianStrategy{
		ind:         indicator.New(cfg),
		stopATRMult: stopATRMult,
		riskPct:     riskPct,
		allowShort:  allowShort,
		atrPeriod:   14,
	}
}

func (s *lorentzianStrategy) Name() string { return "lorentzian" }

func (s *lorentzianStrategy) Reset() {
	s.ind.Reset()
	s.prevClose = 0
	s.rmaATR = 0
	s.atrCount = 0
}

func (s *lorentzianStrategy) atr(bar data.Bar) float64 {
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

func (s *lorentzianStrategy) Next(bar data.Bar) Order {
	atrVal := s.atr(bar)
	r := s.ind.Compute(bar)

	calcOrder := func(sig Signal, isLong bool) Order {
		o := Order{Signal: sig}
		if s.stopATRMult > 0 && atrVal > 0 {
			if isLong {
				o.StopPrice = bar.Close - s.stopATRMult*atrVal
			} else {
				o.StopPrice = bar.Close + s.stopATRMult*atrVal
			}
			if o.StopPrice < 0 {
				o.StopPrice = 0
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

	switch {
	case r.StartLongTrade:
		return calcOrder(EnterLong, true)
	case r.StartShortTrade && s.allowShort:
		return calcOrder(EnterShort, false)
	case r.EndLongTrade:
		return Order{Signal: ExitLong}
	case r.EndShortTrade && s.allowShort:
		return Order{Signal: ExitShort}
	}
	return Order{Signal: Hold}
}

func init() {
	RegisterStrategy("lorentzian", func(params map[string]interface{}) Strategy {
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
		getInt := func(k string, def int) int {
			if v, ok := params[k].(int); ok {
				return v
			}
			if v, ok := params[k].(float64); ok {
				return int(v)
			}
			return def
		}

		cfg := indicator.DefaultSettings()
		cfg.NeighborsCount = getInt("neighborsCount", cfg.NeighborsCount)
		cfg.MaxBarsBack = getInt("maxBarsBack", cfg.MaxBarsBack)
		cfg.FeatureCount = getInt("featureCount", cfg.FeatureCount)
		cfg.KernelH = getInt("kernelH", cfg.KernelH)
		cfg.KernelR = getFloat("kernelR", cfg.KernelR)
		cfg.KernelX = getInt("kernelX", cfg.KernelX)
		cfg.KernelLag = getInt("kernelLag", cfg.KernelLag)
		cfg.UseKernelFilter = getBool("useKernelFilter", cfg.UseKernelFilter)
		cfg.UseKernelSmoothing = getBool("useKernelSmoothing", cfg.UseKernelSmoothing)
		cfg.UseVolatilityFilter = getBool("useVolatilityFilter", cfg.UseVolatilityFilter)
		cfg.UseRegimeFilter = getBool("useRegimeFilter", cfg.UseRegimeFilter)
		cfg.UseADXFilter = getBool("useADXFilter", cfg.UseADXFilter)
		cfg.ADXThreshold = getInt("adxThreshold", cfg.ADXThreshold)
		cfg.RegimeThreshold = getFloat("regimeThreshold", cfg.RegimeThreshold)
		cfg.UseEMAFilter = getBool("useEMAFilter", cfg.UseEMAFilter)
		cfg.EMAPeriod = getInt("emaPeriod", cfg.EMAPeriod)
		cfg.UseSMAFilter = getBool("useSMAFilter", cfg.UseSMAFilter)
		cfg.SMAPeriod = getInt("smaPeriod", cfg.SMAPeriod)
		cfg.UseDynamicExits = getBool("useDynamicExits", cfg.UseDynamicExits)

		stopATRMult := getFloat("stopATRMult", 0)
		riskPct := getFloat("riskPct", 0)
		allowShort := getBool("allowShort", true)

		return newLorentzianStrategy(cfg, stopATRMult, riskPct, allowShort)
	})
}
