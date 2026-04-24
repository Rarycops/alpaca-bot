// cmd/backtest: run a strategy backtest from the command line.
//
// Adds risk-management & methodology flags:
//
//	-adx-min      min ADX to allow entries (0 = off)
//	-adx-len      ADX period (default 14)
//	-sl-atr       stop-loss distance in ATR multiples (0 = off)
//	-risk-pct     % of equity to risk per trade (used with -sl-atr, 0 = all-in)
//	-short        allow short trades on downtrend flip
//	-train-end    YYYY-MM-DD — if set, splits data into IS (up to) and OOS (after)
//	              and prints both summaries.
package main

import (
	"alpaca-bot/src/backtest"
	"alpaca-bot/src/data"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata"
	"github.com/joho/godotenv"
)

func main() {
	// ── Flags ─────────────────────────────────────────────────────────
	symbol := flag.String("symbol", "BTC/USD", "Trading pair (crypto) or ticker (stock)")
	market := flag.String("market", "crypto", "Market type: crypto | stock")
	feed := flag.String("feed", "iex", "Stock data feed: iex (free) | sip")
	tf := flag.String("tf", "1Hour", "Timeframe: 1Min 5Min 15Min 1Hour 4Hour 6Hour 1Day 1Week")
	strategy := flag.String("strategy", "supertrend", "Strategy name")
	startStr := flag.String("start", "", "Start date YYYY-MM-DD (default 1 year ago)")
	endStr := flag.String("end", "", "End date YYYY-MM-DD (default today)")
	trainEnd := flag.String("train-end", "", "YYYY-MM-DD — split IS/OOS at this date")
	capital := flag.Float64("capital", 10000, "Initial capital in USD")
	comm := flag.Float64("comm", 0.1, "Commission %% per trade")
	slip := flag.Float64("slip", 0.05, "Slippage %% per trade")
	fillHA := flag.Bool("fillha", false, "Fill at Heikin-Ashi open")
	period := flag.Int("period", 10, "ATR period (supertrend)")
	mult := flag.Float64("mult", 3.0, "Supertrend multiplier")
	wilder := flag.Bool("wilder", false, "Use Wilder RMA for ATR")
	maLen := flag.Int("ma", 0, "EMA trend filter length (0=off)")
	cooldownN := flag.Int("cooldown", 0, "Cooldown bars after losing trade (0=off)")
	adxLen := flag.Int("adx-len", 14, "ADX period")
	minADX := flag.Float64("adx-min", 0, "Min ADX to allow entries (0=off)")
	slATR := flag.Float64("sl-atr", 0, "Stop-loss in ATR multiples (0=off)")
	riskPct := flag.Float64("risk-pct", 0, "%% of equity to risk per trade (needs -sl-atr, 0=all-in)")
	allowShort := flag.Bool("short", false, "Allow short trades on downtrend flip")
	showTrades := flag.Bool("trades", false, "Print all trades")

	// ── dual-ma flags ─────────────────────────────────────────────────
	maFast := flag.Int("fast", 20, "Fast EMA period (dual-ma)")
	maSlow := flag.Int("slow", 50, "Slow EMA period (dual-ma)")
	maTrend := flag.Int("trend", 200, "Trend EMA period (dual-ma, 0=off)")

	// ── rsi-mr flags ──────────────────────────────────────────────────
	rsiPeriod := flag.Int("rsi-period", 14, "RSI period (rsi-mr)")
	rsiOversold := flag.Float64("rsi-os", 30, "RSI oversold level (rsi-mr)")
	rsiOverbought := flag.Float64("rsi-ob", 70, "RSI overbought level (rsi-mr)")
	rsiExit := flag.Float64("rsi-exit", 50, "RSI exit level (rsi-mr)")
	rsiTrend := flag.Int("rsi-trend", 200, "RSI trend EMA length (rsi-mr, 0=off)")

	// ── lorentzian flags ──────────────────────────────────────────────
	lNeighbors := flag.Int("l-neighbors", 8, "KNN neighbors (lorentzian)")
	lFeatures := flag.Int("l-features", 5, "Feature count 2-5 (lorentzian)")
	lKernelH := flag.Int("l-kernel-h", 8, "Kernel lookback (lorentzian)")
	lDynExit := flag.Bool("l-dyn-exit", false, "Use dynamic kernel exits (lorentzian)")
	lShort := flag.Bool("l-short", true, "Allow short trades (lorentzian, default on)")

	// ── combo flags ───────────────────────────────────────────────────
	comboRSIMax := flag.Float64("rsi-max", 65, "Max RSI for long entry (combo, default 65)")
	comboStPeriod := flag.Int("st-period", 10, "Supertrend ATR period (combo)")
	comboStMult := flag.Float64("st-mult", 3.0, "Supertrend multiplier (combo)")

	flag.Parse()

	// ── Load env ──────────────────────────────────────────────────────
	if err := godotenv.Load(); err != nil {
		log.Printf("WARN: no .env file, using system env")
	}
	if *market == "stock" && os.Getenv("ALPCA_API_KEY_ID") == "" {
		log.Fatal("ALPCA_API_KEY_ID not set (required for stock data)")
	}

	// ── Date range ────────────────────────────────────────────────────
	now := time.Now().UTC()
	start := now.AddDate(-1, 0, 0)
	end := now
	if *startStr != "" {
		t, err := time.Parse("2006-01-02", *startStr)
		if err != nil {
			log.Fatalf("invalid -start: %v", err)
		}
		start = t
	}
	if *endStr != "" {
		t, err := time.Parse("2006-01-02", *endStr)
		if err != nil {
			log.Fatalf("invalid -end: %v", err)
		}
		end = t.Add(24 * time.Hour)
	}

	// ── Fetch bars ────────────────────────────────────────────────────
	parsedTF, err := data.ParseTimeFrame(*tf)
	if err != nil {
		log.Fatalf("ParseTimeFrame: %v", err)
	}
	fmt.Printf("Fetching %s bars for %s [%s → %s]...\n",
		*tf, *symbol, start.Format("2006-01-02"), end.Format("2006-01-02"))

	var barMap map[string][]data.Bar
	switch *market {
	case "stock":
		var stockFeed marketdata.Feed
		if *feed == "sip" {
			stockFeed = marketdata.SIP
		} else {
			stockFeed = marketdata.IEX
		}
		barMap, err = data.FetchStockBars([]string{*symbol}, start, end, parsedTF, stockFeed)
		if err != nil {
			log.Fatalf("FetchStockBars: %v", err)
		}
	default:
		barMap, err = data.FetchCryptoBars([]string{*symbol}, start, end, parsedTF)
		if err != nil {
			log.Fatalf("FetchCryptoBars: %v", err)
		}
	}
	bars, ok := barMap[*symbol]
	if !ok || len(bars) == 0 {
		log.Fatalf("no bars returned for %s", *symbol)
	}
	fmt.Printf("Loaded %d bars\n\n", len(bars))

	// ── Build params ──────────────────────────────────────────────────
	params := map[string]interface{}{
		// supertrend
		"period":      *period,
		"multiplier":  *mult,
		"useWilder":   *wilder,
		"maLen":       *maLen,
		"cooldown":    *cooldownN,
		"adxLen":      *adxLen,
		"minADX":      *minADX,
		"stopATRMult": *slATR,
		"riskPct":     *riskPct,
		"allowShort":  *allowShort,
		// dual-ma
		"fast":  *maFast,
		"slow":  *maSlow,
		"trend": *maTrend,
		// rsi-mr
		"rsiPeriod":  *rsiPeriod,
		"oversold":   *rsiOversold,
		"overbought": *rsiOverbought,
		"exitRSI":    *rsiExit,
		"trendLen":   *rsiTrend,
		// lorentzian
		"neighborsCount":  *lNeighbors,
		"featureCount":    *lFeatures,
		"kernelH":         *lKernelH,
		"useDynamicExits": *lDynExit,
		// combo
		"stPeriod":    *comboStPeriod,
		"stMult":      *comboStMult,
		"rsiMaxEntry": *comboRSIMax,
	}
	// allowShort applies to all strategies; lorentzian has its own flag
	if *strategy == "lorentzian" {
		params["allowShort"] = *lShort
	}
	makeStrat := func() backtest.Strategy {
		s, ok := backtest.CreateStrategy(*strategy, params)
		if !ok {
			log.Fatalf("unknown strategy %q — available: %v", *strategy, backtest.AvailableStrategies())
		}
		return s
	}

	cfg := &backtest.Config{
		InitialCapital: *capital,
		Commission:     *comm / 100,
		Slippage:       *slip / 100,
		FillOnHA:       *fillHA,
	}

	runLabel := func(label string, bars []data.Bar) {
		if len(bars) == 0 {
			fmt.Printf("%s: no bars\n", label)
			return
		}
		s := backtest.Run(makeStrat(), bars, cfg)
		printSummary(label, *strategy, *symbol, *tf, bars, cfg, s, params, *showTrades)
	}

	if *trainEnd != "" {
		te, err := time.Parse("2006-01-02", *trainEnd)
		if err != nil {
			log.Fatalf("invalid -train-end: %v", err)
		}
		var isBars, oosBars []data.Bar
		for _, b := range bars {
			if b.Time.Before(te) {
				isBars = append(isBars, b)
			} else {
				oosBars = append(oosBars, b)
			}
		}
		fmt.Printf("IS: %d bars   OOS: %d bars   (split %s)\n\n",
			len(isBars), len(oosBars), te.Format("2006-01-02"))
		runLabel("IN-SAMPLE", isBars)
		fmt.Println()
		runLabel("OUT-OF-SAMPLE", oosBars)
	} else {
		runLabel("BACKTEST", bars)
	}
}

func printSummary(
	label, strategy, symbol, tf string,
	bars []data.Bar,
	cfg *backtest.Config,
	s backtest.Stats,
	params map[string]interface{},
	showTrades bool,
) {
	sep := "────────────────────────────────────────"
	sign := func(v float64) string {
		if v >= 0 {
			return "+"
		}
		return ""
	}
	bh := (bars[len(bars)-1].Close - bars[0].Close) / bars[0].Close * 100
	fmt.Println(sep)
	fmt.Printf("  %s\n", label)
	fmt.Printf("  Strategy  : %s  (period=%v mult=%v ma=%v cooldown=%v adxMin=%v sl=%v risk=%v short=%v)\n",
		strategy, params["period"], params["multiplier"],
		params["maLen"], params["cooldown"], params["minADX"],
		params["stopATRMult"], params["riskPct"], params["allowShort"])
	fmt.Printf("  Symbol    : %s  %s\n", symbol, tf)
	fmt.Printf("  Period    : %s → %s\n", bars[0].Time.Format("2006-01-02"), bars[len(bars)-1].Time.Format("2006-01-02"))
	fmt.Printf("  Capital   : $%.2f  comm=%.3f%%  slip=%.3f%%  fillHA=%v\n",
		cfg.InitialCapital, cfg.Commission*100, cfg.Slippage*100, cfg.FillOnHA)
	fmt.Println(sep)
	fmt.Printf("  Total Return   : %s%.2f%%\n", sign(s.TotalReturn), s.TotalReturn)
	fmt.Printf("  Buy & Hold     : %s%.2f%%  ($%.2f → $%.2f)\n", sign(bh), bh, bars[0].Close, bars[len(bars)-1].Close)
	fmt.Printf("  CAGR           : %s%.2f%%\n", sign(s.CAGR), s.CAGR)
	fmt.Printf("  Max Drawdown   : -%.2f%%\n", s.MaxDrawdown)
	fmt.Printf("  Sharpe Ratio   : %.2f\n", s.SharpeRatio)
	fmt.Printf("  Win Rate       : %.1f%%\n", s.WinRate)
	fmt.Printf("  Profit Factor  : %.2f\n", s.ProfitFactor)
	fmt.Printf("  Total Trades   : %d  (W=%d  L=%d)\n", s.TotalTrades, s.WinningTrades, s.LosingTrades)
	fmt.Printf("  Avg Win        : +%.2f%%   Avg Loss: -%.2f%%\n", s.AvgWin, s.AvgLoss)
	// Count stop exits
	var stops int
	for _, t := range s.Trades {
		if t.ExitReason == "stop" {
			stops++
		}
	}
	if stops > 0 {
		fmt.Printf("  Stop Exits     : %d / %d\n", stops, s.TotalTrades)
	}
	fmt.Println(sep)

	if showTrades && len(s.Trades) > 0 {
		fmt.Printf("\n%-4s %-7s %-12s %10s %-12s %10s %8s %8s %6s\n",
			"#", "Dir", "Entry Date", "Entry$", "Exit Date", "Exit$", "PnL%", "Cumul%", "Exit")
		fmt.Println("──── ─────── ──────────── ────────── ──────────── ────────── ──────── ──────── ──────")
		cumul := 1.0
		for i, t := range s.Trades {
			cumul *= 1 + t.PnLPct/100
			dir := "▲ long"
			if t.Direction == "short" {
				dir = "▼ short"
			}
			pnlMark := "+"
			if t.PnLPct < 0 {
				pnlMark = ""
			}
			cumulPct := (cumul - 1) * 100
			cumulMark := "+"
			if cumulPct < 0 {
				cumulMark = ""
			}
			fmt.Printf("%-4d %-7s %-12s %10.2f %-12s %10.2f %s%.2f%% %s%.2f%% %6s\n",
				i+1, dir,
				t.EntryTime.Format("Jan 02 2006"), t.EntryPrice,
				t.ExitTime.Format("Jan 02 2006"), t.ExitPrice,
				pnlMark, t.PnLPct,
				cumulMark, cumulPct,
				t.ExitReason,
			)
		}
		fmt.Println()
	}
}
