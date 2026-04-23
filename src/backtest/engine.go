// Package backtest simulates trading strategies against historical bar data.
// One bar at a time is fed to a Strategy; the engine tracks equity, trades,
// and computes summary statistics at the end.
package backtest

import (
	"alpaca-bot/src/data"
	"math"
	"time"
)

// Direction of an open position.
type Direction int

const (
	Flat  Direction = 0
	Long  Direction = 1
	Short Direction = -1
)

// Signal returned by a Strategy each bar.
type Signal int

const (
	Hold       Signal = 0
	EnterLong  Signal = 1
	ExitLong   Signal = 2
	EnterShort Signal = -1
	ExitShort  Signal = -2
)

// Trade records a completed round-trip.
type Trade struct {
	EntryTime  time.Time `json:"entryTime"`
	ExitTime   time.Time `json:"exitTime"`
	Direction  string    `json:"direction"` // "long" | "short"
	EntryPrice float64   `json:"entryPrice"`
	ExitPrice  float64   `json:"exitPrice"`
	PnL        float64   `json:"pnl"`
	PnLPct     float64   `json:"pnlPct"`
}

// Stats summarises a completed backtest.
type Stats struct {
	TotalReturn   float64       `json:"totalReturn"` // % total equity change
	CAGR          float64       `json:"cagr"`        // annualised return %
	MaxDrawdown   float64       `json:"maxDrawdown"` // worst peak-to-trough %
	SharpeRatio   float64       `json:"sharpeRatio"` // annualised Sharpe (0% rf)
	WinRate       float64       `json:"winRate"`     // fraction of winning trades
	TotalTrades   int           `json:"totalTrades"`
	WinningTrades int           `json:"winningTrades"`
	LosingTrades  int           `json:"losingTrades"`
	AvgWin        float64       `json:"avgWin"`  // avg winning trade %
	AvgLoss       float64       `json:"avgLoss"` // avg losing trade %
	ProfitFactor  float64       `json:"profitFactor"`
	Trades        []Trade       `json:"trades"`
	EquityCurve   []EquityPoint `json:"equityCurve"`
}

// EquityPoint is a single data point on the equity curve.
type EquityPoint struct {
	Time   int64   `json:"time"`   // Unix seconds
	Equity float64 `json:"equity"` // absolute value
}

// Strategy is the interface each trading strategy must implement.
// Next is called once per bar (in chronological order).
// It receives the bar and may return a Signal.
type Strategy interface {
	Name() string
	Next(bar data.Bar) Signal
	Reset()
}

// Config holds engine parameters.
type Config struct {
	InitialCapital float64 // default 10 000
	Commission     float64 // per-trade fraction, e.g. 0.001 = 0.1%
	Slippage       float64 // per-trade fraction
}

func defaultConfig() Config {
	return Config{InitialCapital: 10_000, Commission: 0.001, Slippage: 0.0005}
}

// Run replays bars through strategy and returns Stats.
func Run(strategy Strategy, bars []data.Bar, cfg *Config) Stats {
	if cfg == nil {
		d := defaultConfig()
		cfg = &d
	}
	strategy.Reset()

	capital := cfg.InitialCapital
	equity := capital
	pos := Flat
	entryPrice := 0.0
	var entryTime time.Time
	entryDir := ""

	var trades []Trade
	var equityCurve []EquityPoint
	peakEquity := equity
	maxDD := 0.0

	var returns []float64
	prevEquity := equity

	for _, bar := range bars {
		sig := strategy.Next(bar)

		// Close existing position if signal reverses or exits
		if pos == Long && (sig == ExitLong || sig == EnterShort) {
			exit := bar.Close * (1 - cfg.Slippage)
			cost := exit * cfg.Commission
			pnl := (exit - entryPrice - cost) / entryPrice * 100
			trades = append(trades, Trade{
				EntryTime: entryTime, ExitTime: bar.Time,
				Direction: entryDir, EntryPrice: entryPrice, ExitPrice: exit,
				PnL: pnl, PnLPct: pnl,
			})
			equity *= 1 + (exit-entryPrice-cost)/entryPrice
			pos = Flat
		} else if pos == Short && (sig == ExitShort || sig == EnterLong) {
			exit := bar.Close * (1 + cfg.Slippage)
			cost := exit * cfg.Commission
			pnl := (entryPrice - exit - cost) / entryPrice * 100
			trades = append(trades, Trade{
				EntryTime: entryTime, ExitTime: bar.Time,
				Direction: entryDir, EntryPrice: entryPrice, ExitPrice: exit,
				PnL: pnl, PnLPct: pnl,
			})
			equity *= 1 + (entryPrice-exit-cost)/entryPrice
			pos = Flat
		}

		// Open new position
		if pos == Flat {
			if sig == EnterLong {
				entryPrice = bar.Close * (1 + cfg.Slippage)
				entryTime = bar.Time
				entryDir = "long"
				pos = Long
			} else if sig == EnterShort {
				entryPrice = bar.Close * (1 - cfg.Slippage)
				entryTime = bar.Time
				entryDir = "short"
				pos = Short
			}
		}

		// Mark-to-market equity
		mtmEquity := equity
		if pos == Long {
			mtmEquity = equity * (bar.Close / entryPrice)
		} else if pos == Short {
			mtmEquity = equity * (2 - bar.Close/entryPrice)
		}

		if mtmEquity > peakEquity {
			peakEquity = mtmEquity
		}
		dd := (peakEquity - mtmEquity) / peakEquity * 100
		if dd > maxDD {
			maxDD = dd
		}

		ret := (mtmEquity - prevEquity) / prevEquity
		returns = append(returns, ret)
		prevEquity = mtmEquity

		equityCurve = append(equityCurve, EquityPoint{
			Time: bar.Time.Unix(), Equity: math.Round(mtmEquity*100) / 100,
		})
	}

	// Close any open position at last bar close
	if pos != Flat && len(bars) > 0 {
		last := bars[len(bars)-1]
		var exit, pnl float64
		if pos == Long {
			exit = last.Close * (1 - cfg.Slippage)
			cost := exit * cfg.Commission
			pnl = (exit - entryPrice - cost) / entryPrice * 100
			equity *= 1 + (exit-entryPrice-cost)/entryPrice
		} else {
			exit = last.Close * (1 + cfg.Slippage)
			cost := exit * cfg.Commission
			pnl = (entryPrice - exit - cost) / entryPrice * 100
			equity *= 1 + (entryPrice-exit-cost)/entryPrice
		}
		trades = append(trades, Trade{
			EntryTime: entryTime, ExitTime: last.Time,
			Direction: entryDir, EntryPrice: entryPrice, ExitPrice: last.Close,
			PnL: pnl, PnLPct: pnl,
		})
	}

	// ── Summary stats ─────────────────────────────────────────────────────
	totalReturn := (equity - cfg.InitialCapital) / cfg.InitialCapital * 100

	var years float64
	if len(bars) >= 2 {
		dur := bars[len(bars)-1].Time.Sub(bars[0].Time)
		years = dur.Hours() / 8760
	}
	cagr := 0.0
	if years > 0 {
		cagr = (math.Pow(equity/cfg.InitialCapital, 1/years) - 1) * 100
	}

	// Sharpe: mean daily return / stddev, annualised by sqrt(252)
	sharpe := 0.0
	if len(returns) > 1 {
		mean := mean(returns)
		std := stddev(returns, mean)
		if std > 0 {
			sharpe = mean / std * math.Sqrt(252)
		}
	}

	wins, losses := 0, 0
	var grossWin, grossLoss, sumWin, sumLoss float64
	for _, t := range trades {
		if t.PnL > 0 {
			wins++
			grossWin += t.PnL
			sumWin += t.PnL
		} else {
			losses++
			grossLoss += math.Abs(t.PnL)
			sumLoss += math.Abs(t.PnL)
		}
	}
	winRate := 0.0
	if len(trades) > 0 {
		winRate = float64(wins) / float64(len(trades)) * 100
	}
	avgWin, avgLoss := 0.0, 0.0
	if wins > 0 {
		avgWin = sumWin / float64(wins)
	}
	if losses > 0 {
		avgLoss = sumLoss / float64(losses)
	}
	pf := 0.0
	if grossLoss > 0 {
		pf = grossWin / grossLoss
	}

	return Stats{
		TotalReturn:   math.Round(totalReturn*100) / 100,
		CAGR:          math.Round(cagr*100) / 100,
		MaxDrawdown:   math.Round(maxDD*100) / 100,
		SharpeRatio:   math.Round(sharpe*100) / 100,
		WinRate:       math.Round(winRate*100) / 100,
		TotalTrades:   len(trades),
		WinningTrades: wins,
		LosingTrades:  losses,
		AvgWin:        math.Round(avgWin*100) / 100,
		AvgLoss:       math.Round(avgLoss*100) / 100,
		ProfitFactor:  math.Round(pf*100) / 100,
		Trades:        trades,
		EquityCurve:   equityCurve,
	}
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s float64
	for _, v := range xs {
		s += v
	}
	return s / float64(len(xs))
}

func stddev(xs []float64, m float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	var v float64
	for _, x := range xs {
		d := x - m
		v += d * d
	}
	return math.Sqrt(v / float64(len(xs)-1))
}
