// cmd/walkforward: simple walk-forward analysis for the Supertrend strategy.
//
// Splits the full date range into N sequential windows of equal length. For
// each window, it searches over (period, multiplier) combinations on the
// first -train-frac fraction of the window and reports the result of the
// SINGLE best parameter set applied to the remaining OOS portion of that
// window. Aggregates all OOS returns across windows for a "real" performance
// estimate that avoids look-ahead bias.
//
// Example:
//
//	go run ./cmd/walkforward -symbol BTC/USD -tf 6Hour \
//	    -start 2020-01-01 -end 2025-11-01 \
//	    -windows 5 -train-frac 0.7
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
	symbol := flag.String("symbol", "BTC/USD", "Symbol")
	market := flag.String("market", "crypto", "crypto | stock")
	feed := flag.String("feed", "iex", "iex | sip (stock)")
	tf := flag.String("tf", "6Hour", "Timeframe")
	startStr := flag.String("start", "", "YYYY-MM-DD")
	endStr := flag.String("end", "", "YYYY-MM-DD")
	windows := flag.Int("windows", 5, "Number of walk-forward windows")
	trainFrac := flag.Float64("train-frac", 0.7, "Fraction of each window used for training")
	capital := flag.Float64("capital", 10000, "Initial capital")
	comm := flag.Float64("comm", 0.1, "Commission %%")
	slip := flag.Float64("slip", 0.05, "Slippage %%")
	fillHA := flag.Bool("fillha", false, "Fill at HA open")
	allowShort := flag.Bool("short", false, "Allow shorts")
	slATR := flag.Float64("sl-atr", 0, "Stop-loss ATR mult (0=off)")
	riskPct := flag.Float64("risk-pct", 0, "Risk %% per trade")
	minADX := flag.Float64("adx-min", 0, "Min ADX (0=off)")
	flag.Parse()

	if err := godotenv.Load(); err != nil {
		log.Printf("WARN: no .env")
	}
	if *market == "stock" && os.Getenv("ALPCA_API_KEY_ID") == "" {
		log.Fatal("ALPCA_API_KEY_ID required for stock data")
	}

	now := time.Now().UTC()
	start := now.AddDate(-3, 0, 0)
	end := now
	if *startStr != "" {
		t, _ := time.Parse("2006-01-02", *startStr)
		start = t
	}
	if *endStr != "" {
		t, _ := time.Parse("2006-01-02", *endStr)
		end = t.Add(24 * time.Hour)
	}

	parsedTF, err := data.ParseTimeFrame(*tf)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf("Fetching %s %s [%s → %s]...\n", *tf, *symbol,
		start.Format("2006-01-02"), end.Format("2006-01-02"))

	var barMap map[string][]data.Bar
	if *market == "stock" {
		f := marketdata.IEX
		if *feed == "sip" {
			f = marketdata.SIP
		}
		barMap, err = data.FetchStockBars([]string{*symbol}, start, end, parsedTF, f)
	} else {
		barMap, err = data.FetchCryptoBars([]string{*symbol}, start, end, parsedTF)
	}
	if err != nil {
		log.Fatal(err)
	}
	bars := barMap[*symbol]
	if len(bars) < 200 {
		log.Fatalf("not enough bars: %d", len(bars))
	}
	fmt.Printf("Loaded %d bars\n\n", len(bars))

	cfg := &backtest.Config{
		InitialCapital: *capital,
		Commission:     *comm / 100,
		Slippage:       *slip / 100,
		FillOnHA:       *fillHA,
	}

	// Parameter grid (deliberately small to keep things fast).
	periods := []int{7, 10, 14, 20}
	mults := []float64{2.0, 2.5, 3.0, 3.5, 4.0}

	windowSize := len(bars) / *windows
	if windowSize < 50 {
		log.Fatalf("windows too small (windowSize=%d)", windowSize)
	}

	fmt.Printf("%-4s %-12s %-12s %-20s %8s %8s %8s %8s\n",
		"#", "Train End", "Test End", "Best Params", "IS Ret", "OOS Ret", "B&H OOS", "Trades")
	fmt.Println("──── ──────────── ──────────── ──────────────────── ──────── ──────── ──────── ────────")

	var oosReturns []float64
	var bhReturns []float64
	cumul := 1.0
	bhCumul := 1.0

	for w := 0; w < *windows; w++ {
		winStart := w * windowSize
		winEnd := winStart + windowSize
		if w == *windows-1 {
			winEnd = len(bars)
		}
		winBars := bars[winStart:winEnd]
		splitIdx := int(float64(len(winBars)) * *trainFrac)
		if splitIdx < 50 || len(winBars)-splitIdx < 20 {
			continue
		}
		isBars := winBars[:splitIdx]
		oosBars := winBars[splitIdx:]

		// Grid search on IS
		bestRet := -1e9
		bestP := 10
		bestM := 3.0
		for _, p := range periods {
			for _, m := range mults {
				params := map[string]interface{}{
					"period":      p,
					"multiplier":  m,
					"useWilder":   false,
					"adxLen":      14,
					"minADX":      *minADX,
					"stopATRMult": *slATR,
					"riskPct":     *riskPct,
					"allowShort":  *allowShort,
				}
				strat, _ := backtest.CreateStrategy("supertrend", params)
				st := backtest.Run(strat, isBars, cfg)
				if st.TotalReturn > bestRet {
					bestRet = st.TotalReturn
					bestP = p
					bestM = m
				}
			}
		}

		// Evaluate best on OOS
		params := map[string]interface{}{
			"period":      bestP,
			"multiplier":  bestM,
			"useWilder":   false,
			"adxLen":      14,
			"minADX":      *minADX,
			"stopATRMult": *slATR,
			"riskPct":     *riskPct,
			"allowShort":  *allowShort,
		}
		strat, _ := backtest.CreateStrategy("supertrend", params)
		oosStats := backtest.Run(strat, oosBars, cfg)
		bh := (oosBars[len(oosBars)-1].Close - oosBars[0].Close) / oosBars[0].Close * 100

		oosReturns = append(oosReturns, oosStats.TotalReturn)
		bhReturns = append(bhReturns, bh)
		cumul *= 1 + oosStats.TotalReturn/100
		bhCumul *= 1 + bh/100

		fmt.Printf("%-4d %-12s %-12s p=%-2d m=%-4.1f          %+7.2f%% %+7.2f%% %+7.2f%% %8d\n",
			w+1,
			isBars[len(isBars)-1].Time.Format("2006-01-02"),
			oosBars[len(oosBars)-1].Time.Format("2006-01-02"),
			bestP, bestM,
			bestRet, oosStats.TotalReturn, bh, oosStats.TotalTrades)
	}

	fmt.Println()
	fmt.Printf("  Avg OOS Return : %+.2f%%   (B&H avg: %+.2f%%)\n",
		mean(oosReturns), mean(bhReturns))
	fmt.Printf("  Cumulative OOS : %+.2f%%   (B&H:     %+.2f%%)\n",
		(cumul-1)*100, (bhCumul-1)*100)
	winRate := 0.0
	for _, r := range oosReturns {
		if r > 0 {
			winRate++
		}
	}
	if len(oosReturns) > 0 {
		fmt.Printf("  Positive Windows: %d / %d (%.0f%%)\n",
			int(winRate), len(oosReturns), winRate/float64(len(oosReturns))*100)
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
