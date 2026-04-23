package backtest

import (
	"alpaca-bot/src/data"
	"alpaca-bot/src/indicator"
	"math"
)

// haWickStrategy combines three filters:
//
//  1. Heikin-Ashi wick shape for entry confirmation.
//  2. ADX trend filter to skip sideways markets.
//  3. Lorentzian kernel color as direction gate + immediate exit trigger.
//
// Entry rules:
//   - EnterLong : HA NoLower AND ADX trending AND kernel is bullish (green)
//   - EnterShort: HA NoUpper AND ADX trending AND kernel is bearish (red)
//
// Exit rules (always, no ADX requirement):
//   - Kernel flips red (IsBearishChange) → exit long immediately
//   - Kernel flips green (IsBullishChange) → exit short immediately
//   - HA doji or bottom wick > top wick → exit current position
type haWickStrategy struct {
	ha           *indicator.HeikinAshi
	adxH         indicator.Handler
	lor          *indicator.Indicator
	adxMin       float64
	equalWickTol float64
	pos          Signal
}

func newHAWickStrategy(equalWickTol, adxMin float64, useADX bool) *haWickStrategy {
	if equalWickTol <= 0 {
		equalWickTol = 0.1
	}
	if adxMin <= 0 {
		adxMin = 25
	}
	var adxH indicator.Handler
	if useADX {
		adxH, _ = indicator.Create("adx", nil)
	}
	return &haWickStrategy{
		ha:           indicator.NewHeikinAshi(nil),
		adxH:         adxH,
		lor:          indicator.New(indicator.DefaultSettings()),
		adxMin:       adxMin,
		equalWickTol: equalWickTol,
	}
}

func (s *haWickStrategy) Name() string { return "ha-wick+adx+lor" }

func (s *haWickStrategy) Reset() {
	useADX := s.adxH != nil
	*s = *newHAWickStrategy(s.equalWickTol, s.adxMin, useADX)
}

func (s *haWickStrategy) Next(bar data.Bar) Signal {
	pair := s.ha.Compute(bar)
	ha := pair.HA

	// ADX filter.
	trending := true
	if s.adxH != nil {
		out := s.adxH.Update(bar)
		trending = out.Values["adx"] > s.adxMin
	}

	// Lorentzian kernel direction.
	lorResult := s.lor.Compute(bar)
	ks := lorResult.KernelSignals
	kernelBullish := ks.IsBullishRate
	kernelBearish := ks.IsBearishRate

	topWick := ha.High - math.Max(ha.Open, ha.Close)
	botWick := math.Min(ha.Open, ha.Close) - ha.Low
	totalRange := ha.High - ha.Low

	isDoji := totalRange > 0 && math.Abs(topWick-botWick)/totalRange < s.equalWickTol
	isBearishWick := botWick > topWick

	var sig Signal

	// ── Immediate exits on kernel color flip (highest priority) ───────────
	if s.pos == EnterLong && ks.IsBearishChange {
		sig = ExitLong
	} else if s.pos == EnterShort && ks.IsBullishChange {
		sig = ExitShort
	}

	// ── HA-shape exits ─────────────────────────────────────────────────────
	if sig == Hold && (isDoji || isBearishWick) {
		if s.pos == EnterLong {
			sig = ExitLong
		} else if s.pos == EnterShort {
			sig = ExitShort
		}
	}

	// ── Entries: HA shape + ADX + kernel direction ─────────────────────────
	if sig == Hold {
		switch {
		case ha.NoLower && !isDoji && trending && kernelBullish:
			sig = EnterLong
		case ha.NoUpper && !isDoji && trending && kernelBearish:
			sig = EnterShort
		}
	}

	if sig != Hold {
		s.pos = sig
	}
	return sig
}

func init() {
	RegisterStrategy("ha-wick+adx+lor", func(params map[string]interface{}) Strategy {
		tol := 0.1
		if v, ok := params["equalWickTol"].(float64); ok {
			tol = v
		}
		adxMin := 25.0
		if v, ok := params["adxMin"].(float64); ok {
			adxMin = v
		}
		useADX := true
		if v, ok := params["useADX"].(bool); ok {
			useADX = v
		}
		return newHAWickStrategy(tol, adxMin, useADX)
	})
}
