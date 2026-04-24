// cmd/portfolio: run the same strategy across a basket of symbols and
// aggregate the equity curves. Each symbol gets an equal slice of capital;
// final portfolio return is the geometric average of per-symbol returns.
//
// Example:
//
//	go run ./cmd/portfolio -symbols BTC/USD,ETH/USD,SOL/USD -tf 6Hour \
//	    -start 2023-01-01 -end 2025-11-01 -mult 3.5
package main

import (
	"alpaca-bot/src/backtest"
	"alpaca-bot/src/data"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"strings"
	"time"

	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata"
	"github.com/joho/godotenv"
)

func main() {
	symbolsFlag := flag.String("symbols", "BTC/USD,ETH/USD", "Comma-separated symbols")
	market := flag.String("market", "crypto", "crypto | stock")
	feed := flag.String("feed", "iex", "iex | sip")
	tf := flag.String("tf", "6Hour", "Timeframe")
	startStr := flag.String("start", "", "YYYY-MM-DD")
	endStr := flag.String("end", "", "YYYY-MM-DD")
	capital := flag.Float64("capital", 10000, "Total portfolio capital")
	comm := flag.Float64("comm", 0.1, "Commission %%")
	slip := flag.Float64("slip", 0.05, "Slippage %%")
	fillHA := flag.Bool("fillha", false, "Fill at HA open")
	period := flag.Int("period", 10, "ATR period")
	mult := flag.Float64("mult", 3.0, "Multiplier")
	maLen := flag.Int("ma", 0, "EMA trend filter")
	cooldown := flag.Int("cooldown", 0, "Cooldown bars")
	minADX := flag.Float64("adx-min", 0, "Min ADX")
	slATR := flag.Float64("sl-atr", 0, "Stop-loss ATR mult")
	riskPct := flag.Float64("risk-pct", 0, "Risk %% per trade")
	allowShort := flag.Bool("short", false, "Allow shorts")
	flag.Parse()

	if err := godotenv.Load(); err != nil {
		log.Printf("WARN: no .env")
	}
	if *market == "stock" && os.Getenv("ALPCA_API_KEY_ID") == "" {
		log.Fatal("ALPCA_API_KEY_ID required for stocks")
	}

	syms := strings.Split(*symbolsFlag, ",")
	for i := range syms {
		syms[i] = strings.TrimSpace(syms[i])
	}

	now := time.Now().UTC()
	start := now.AddDate(-1, 0, 0)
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

	var barMap map[string][]data.Bar
	if *market == "stock" {
		f := marketdata.IEX
		if *feed == "sip" {
			f = marketdata.SIP
		}
		barMap, err = data.FetchStockBars(syms, start, end, parsedTF, f)
	} else {
		barMap, err = data.FetchCryptoBars(syms, start, end, parsedTF)
	}
	if err != nil {
		log.Fatal(err)
	}

	// Per-symbol capital
	perSymCap := *capital / float64(len(syms))
	cfg := &backtest.Config{
		InitialCapital: perSymCap,
		Commission:     *comm / 100,
		Slippage:       *slip / 100,
		FillOnHA:       *fillHA,
	}

	params := map[string]interface{}{
		"period":      *period,
		"multiplier":  *mult,
		"useWilder":   false,
		"maLen":       *maLen,
		"cooldown":    *cooldown,
		"adxLen":      14,
		"minADX":      *minADX,
		"stopATRMult": *slATR,
		"riskPct":     *riskPct,
		"allowShort":  *allowShort,
	}

	sep := "────────────────────────────────────────────────────────────────"
	fmt.Println(sep)
	fmt.Printf("  PORTFOLIO  %s  %s  [%s → %s]  per-symbol capital: $%.2f\n",
		*market, *tf, start.Format("2006-01-02"), end.Format("2006-01-02"), perSymCap)
	fmt.Println(sep)
	fmt.Printf("%-12s %10s %10s %10s %8s %8s %8s %6s\n",
		"Symbol", "Bars", "Return%", "B&H%", "MaxDD%", "Sharpe", "Trades", "W/L")
	fmt.Println("──────────── ────────── ────────── ────────── ──────── ──────── ──────── ──────")

	totalFinal := 0.0
	totalBhFinal := 0.0
	totalInitial := 0.0
	var retVec, bhVec []float64
	loaded := 0

	for _, sym := range syms {
		bars, ok := barMap[sym]
		if !ok || len(bars) < 50 {
			fmt.Printf("%-12s %10s  (no data)\n", sym, "-")
			continue
		}
		loaded++
		strat, ok := backtest.CreateStrategy("supertrend", params)
		if !ok {
			log.Fatal("unknown strategy")
		}
		s := backtest.Run(strat, bars, cfg)
		bh := (bars[len(bars)-1].Close - bars[0].Close) / bars[0].Close * 100

		finalEq := perSymCap * (1 + s.TotalReturn/100)
		bhFinal := perSymCap * (1 + bh/100)
		totalFinal += finalEq
		totalBhFinal += bhFinal
		totalInitial += perSymCap
		retVec = append(retVec, s.TotalReturn)
		bhVec = append(bhVec, bh)

		fmt.Printf("%-12s %10d %+9.2f%% %+9.2f%% %8.2f %8.2f %8d %3d/%d\n",
			sym, len(bars), s.TotalReturn, bh,
			s.MaxDrawdown, s.SharpeRatio, s.TotalTrades,
			s.WinningTrades, s.LosingTrades)
	}

	if loaded == 0 {
		log.Fatal("no symbols returned data")
	}

	fmt.Println(sep)
	portRet := (totalFinal - totalInitial) / totalInitial * 100
	portBh := (totalBhFinal - totalInitial) / totalInitial * 100
	avgRet := mean(retVec)
	stdRet := stddev(retVec, avgRet)

	fmt.Printf("  Portfolio Return : %+.2f%%    (B&H equal-weight: %+.2f%%)\n", portRet, portBh)
	fmt.Printf("  Avg Symbol Ret   : %+.2f%%  σ=%.2f%%\n", avgRet, stdRet)
	fmt.Printf("  Avg B&H Ret      : %+.2f%%\n", mean(bhVec))
	winners := 0
	for _, r := range retVec {
		if r > 0 {
			winners++
		}
	}
	fmt.Printf("  Winning Symbols  : %d / %d\n", winners, len(retVec))
	fmt.Println(sep)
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
