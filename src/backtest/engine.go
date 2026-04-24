// Package backtest simulates trading strategies against historical bar data.
// One bar at a time is fed to a Strategy; the engine tracks equity, trades,
// and computes summary statistics at the end.
package backtest

import (
	"alpaca-bot/src/data"
	"alpaca-bot/src/indicator"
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

// Order is what a Strategy returns each bar.  It extends a raw Signal with
// optional risk-management fields:
//
//	StopPrice — protective stop. 0 = no stop (exit only on opposite signal).
//	SizeFrac  — fraction of equity to allocate. 0 → 1.0 (all-in).
//	            Clamped to [0, 1]; leverage is not supported.
type Order struct {
	Signal    Signal
	StopPrice float64
	SizeFrac  float64
}

// Trade records a completed round-trip.
type Trade struct {
	EntryTime  time.Time `json:"entryTime"`
	ExitTime   time.Time `json:"exitTime"`
	Direction  string    `json:"direction"` // "long" | "short"
	EntryPrice float64   `json:"entryPrice"`
	ExitPrice  float64   `json:"exitPrice"`
	SizeFrac   float64   `json:"sizeFrac"`
	PnL        float64   `json:"pnl"`
	PnLPct     float64   `json:"pnlPct"`
	ExitReason string    `json:"exitReason"` // "signal" | "stop" | "end"
}

// Stats summarises a completed backtest.
type Stats struct {
	TotalReturn   float64       `json:"totalReturn"`
	CAGR          float64       `json:"cagr"`
	MaxDrawdown   float64       `json:"maxDrawdown"`
	SharpeRatio   float64       `json:"sharpeRatio"`
	WinRate       float64       `json:"winRate"`
	TotalTrades   int           `json:"totalTrades"`
	WinningTrades int           `json:"winningTrades"`
	LosingTrades  int           `json:"losingTrades"`
	AvgWin        float64       `json:"avgWin"`
	AvgLoss       float64       `json:"avgLoss"`
	ProfitFactor  float64       `json:"profitFactor"`
	Trades        []Trade       `json:"trades"`
	EquityCurve   []EquityPoint `json:"equityCurve"`
}

// EquityPoint is a single data point on the equity curve.
type EquityPoint struct {
	Time   int64   `json:"time"`
	Equity float64 `json:"equity"`
}

// Strategy is the interface each trading strategy must implement.
// Next is called once per bar (chronological order) and returns an Order.
type Strategy interface {
	Name() string
	Next(bar data.Bar) Order
	Reset()
}

// Config holds engine parameters.
type Config struct {
	InitialCapital float64
	Commission     float64 // per-trade fraction, e.g. 0.001 = 0.1%
	Slippage       float64 // per-trade fraction
	FillOnHA       bool    // fill at HA open (matches TradingView HA chart)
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

	equity := cfg.InitialCapital
	pos := Flat
	entryPrice := 0.0
	stopPrice := 0.0
	posFrac := 0.0
	var entryTime time.Time
	entryDir := ""

	var trades []Trade
	var equityCurve []EquityPoint
	peakEquity := equity
	maxDD := 0.0

	var returns []float64
	prevEquity := equity

	// Orders are computed at previous bar close and executed at this bar open
	// (TradingView semantics).
	pendingOrder := Order{Signal: Hold}

	var ha *indicator.HeikinAshi
	if cfg.FillOnHA {
		ha = indicator.NewHeikinAshi(nil)
	}

	// closePosition records a completed trade at exitPx.
	closePosition := func(exitPx float64, exitTime time.Time, reason string) {
		if pos == Flat {
			return
		}
		var effExit, pnlPct float64
		if pos == Long {
			effExit = exitPx * (1 - cfg.Slippage)
			cost := effExit * cfg.Commission
			pnlPct = posFrac * (effExit - entryPrice - cost) / entryPrice * 100
			equity *= 1 + posFrac*(effExit-entryPrice-cost)/entryPrice
		} else { // Short
			effExit = exitPx * (1 + cfg.Slippage)
			cost := effExit * cfg.Commission
			pnlPct = posFrac * (entryPrice - effExit - cost) / entryPrice * 100
			equity *= 1 + posFrac*(entryPrice-effExit-cost)/entryPrice
		}
		trades = append(trades, Trade{
			EntryTime:  entryTime,
			ExitTime:   exitTime,
			Direction:  entryDir,
			EntryPrice: entryPrice,
			ExitPrice:  effExit,
			SizeFrac:   posFrac,
			PnL:        pnlPct,
			PnLPct:     pnlPct,
			ExitReason: reason,
		})
		pos = Flat
		posFrac = 0
		stopPrice = 0
	}

	for _, bar := range bars {
		var haOpen float64
		if ha != nil {
			pair := ha.Compute(bar)
			haOpen = pair.HA.Open
		}

		// ── Execute previous bar's pending order at this bar's open ─────
		if pendingOrder.Signal != Hold {
			execPrice := bar.Open
			if ha != nil {
				execPrice = haOpen
			}
			sig := pendingOrder.Signal
			reqStop := pendingOrder.StopPrice
			reqSize := pendingOrder.SizeFrac
			pendingOrder = Order{Signal: Hold}

			// Close opposite position first
			if pos == Long && (sig == ExitLong || sig == EnterShort) {
				closePosition(execPrice, bar.Time, "signal")
			} else if pos == Short && (sig == ExitShort || sig == EnterLong) {
				closePosition(execPrice, bar.Time, "signal")
			}

			// Open new position
			if pos == Flat {
				frac := reqSize
				if frac <= 0 {
					frac = 1.0
				}
				if frac > 1.0 {
					frac = 1.0
				}
				if sig == EnterLong {
					entryPrice = execPrice * (1 + cfg.Slippage)
					entryTime = bar.Time
					entryDir = "long"
					pos = Long
					posFrac = frac
					stopPrice = reqStop
				} else if sig == EnterShort {
					entryPrice = execPrice * (1 - cfg.Slippage)
					entryTime = bar.Time
					entryDir = "short"
					pos = Short
					posFrac = frac
					stopPrice = reqStop
				}
			}
		}

		// ── Intrabar stop-loss check ────────────────────────────────────
		// Stops fill at stop price, unless the bar gapped through the stop
		// (in which case we fill at bar.Open — conservative).
		if pos == Long && stopPrice > 0 && bar.Low <= stopPrice {
			fill := stopPrice
			if bar.Open < stopPrice {
				fill = bar.Open
			}
			closePosition(fill, bar.Time, "stop")
		} else if pos == Short && stopPrice > 0 && bar.High >= stopPrice {
			fill := stopPrice
			if bar.Open > stopPrice {
				fill = bar.Open
			}
			closePosition(fill, bar.Time, "stop")
		}

		// ── Ask strategy for next order (fills next bar open) ───────────
		pendingOrder = strategy.Next(bar)

		// ── Mark-to-market equity ───────────────────────────────────────
		mtmEquity := equity
		if pos == Long {
			mtmEquity = equity * (1 + posFrac*(bar.Close-entryPrice)/entryPrice)
		} else if pos == Short {
			mtmEquity = equity * (1 + posFrac*(entryPrice-bar.Close)/entryPrice)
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

	// Close open position at last bar close
	if pos != Flat && len(bars) > 0 {
		last := bars[len(bars)-1]
		closePosition(last.Close, last.Time, "end")
	}

	// ── Summary stats ───────────────────────────────────────────────────
	totalReturn := (equity - cfg.InitialCapital) / cfg.InitialCapital * 100

	var years float64
	if len(bars) >= 2 {
		dur := bars[len(bars)-1].Time.Sub(bars[0].Time)
		years = dur.Hours() / 8760
	}
	cagr := 0.0
	if years > 0 && equity > 0 {
		cagr = (math.Pow(equity/cfg.InitialCapital, 1/years) - 1) * 100
	}

	sharpe := 0.0
	if len(returns) > 1 {
		m := mean(returns)
		std := stddev(returns, m)
		if std > 0 {
			sharpe = m / std * math.Sqrt(252)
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
