// backtest.go – run S001 (or any Strategy) against Alpaca historical crypto bars.
//
// Usage:
//
//	go run backtest.go \
//	  -symbols BTC/USD,ETH/USD \
//	  -start  2024-01-01 \
//	  -end    2024-12-31 \
//	  -tf     1Min \
//	  -loc    us
//
// Credentials are read from the same env vars as main.go:
//
//	ALPCA_API_KEY_ID   / ALPCA_API_SECRET_KEY
//
// or from a .env file in the working directory.
package main

import (
	"alpaca-bot/src/data"
	strategy "alpaca-bot/src/strategies"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// ---------------------------------------------------------------------------
// Alpaca historical-bars API types
// ---------------------------------------------------------------------------

type alpacaBar struct {
	T  time.Time `json:"t"`
	O  float64   `json:"o"`
	H  float64   `json:"h"`
	L  float64   `json:"l"`
	C  float64   `json:"c"`
	V  float64   `json:"v"`
	VW float64   `json:"vw"`
	N  int       `json:"n"`
}

type barsResponse struct {
	Bars          map[string][]alpacaBar `json:"bars"`
	NextPageToken *string                `json:"next_page_token"`
}

// fetchBars pages through the historical-bars endpoint for every symbol and
// returns bars sorted by time (ascending).  Uses the v1beta3 crypto endpoint.
func fetchBars(apiKey, apiSecret, loc string, symbols []string, tf, start, end string) (map[string][]alpacaBar, error) {
	result := make(map[string][]alpacaBar)

	baseURL := fmt.Sprintf("https://data.alpaca.markets/v1beta3/crypto/%s/bars", loc)
	symbolParam := strings.Join(symbols, ",")

	var nextToken *string

	client := &http.Client{Timeout: 30 * time.Second}

	for {
		params := url.Values{}
		params.Set("symbols", symbolParam)
		params.Set("timeframe", tf)
		params.Set("start", start)
		params.Set("end", end)
		params.Set("limit", "1000")
		params.Set("sort", "asc")
		if nextToken != nil {
			params.Set("page_token", *nextToken)
		}

		req, err := http.NewRequest("GET", baseURL+"?"+params.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("APCA-API-KEY-ID", apiKey)
		req.Header.Set("APCA-API-SECRET-KEY", apiSecret)

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("HTTP request failed: %w", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("API error %d: %s", resp.StatusCode, string(body))
		}

		var page barsResponse
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("JSON decode: %w", err)
		}

		for sym, bars := range page.Bars {
			result[sym] = append(result[sym], bars...)
		}

		if page.NextPageToken == nil || *page.NextPageToken == "" {
			break
		}
		nextToken = page.NextPageToken
	}

	return result, nil
}

// ---------------------------------------------------------------------------
// Convert Alpaca bar → data.Bar (the type your live pipeline uses)
// ---------------------------------------------------------------------------

func toDataBar(sym string, b alpacaBar) data.Bar {
	return data.Bar{
		Symbol: sym,
		Time:   b.T,
		Open:   b.O,
		High:   b.H,
		Low:    b.L,
		Close:  b.C,
		Volume: b.V,
		VWAP:   b.VW,
		Trades: b.N,
	}
}

// ---------------------------------------------------------------------------
// Trade / result tracking
// ---------------------------------------------------------------------------

type Trade struct {
	Symbol     string
	EntryTime  time.Time
	EntryPrice float64
	ExitTime   time.Time
	ExitPrice  float64
	PnL        float64
	PnLPct     float64
}

type SymbolResult struct {
	Symbol    string
	Trades    []Trade
	OpenEntry *Trade // nil if flat at end of data
	TotalPnL  float64
	WinCount  int
	LossCount int
	MaxDD     float64 // max drawdown in PnL terms
}

func newSymbolResult(sym string) *SymbolResult {
	return &SymbolResult{Symbol: sym}
}

func (r *SymbolResult) record(t Trade) {
	r.Trades = append(r.Trades, t)
	r.TotalPnL += t.PnL
	if t.PnL >= 0 {
		r.WinCount++
	} else {
		r.LossCount++
	}
	// running max-drawdown (simple peak-to-trough on cumulative PnL)
	peak := 0.0
	cumPnL := 0.0
	for _, tr := range r.Trades {
		cumPnL += tr.PnL
		if cumPnL > peak {
			peak = cumPnL
		}
		dd := peak - cumPnL
		if dd > r.MaxDD {
			r.MaxDD = dd
		}
	}
}

func (r *SymbolResult) print() {
	total := r.WinCount + r.LossCount
	winRate := 0.0
	if total > 0 {
		winRate = float64(r.WinCount) / float64(total) * 100
	}
	avgPnL := 0.0
	if total > 0 {
		avgPnL = r.TotalPnL / float64(total)
	}

	fmt.Printf("\n  %-22s %-10s  %-22s %-10s  %8s\n",
		"Entry time", "Entry px", "Exit time", "Exit px", "PnL %")
	fmt.Printf("  %s\n", strings.Repeat("-", 80))
	for _, t := range r.Trades {
		sign := "+"
		if t.PnL < 0 {
			sign = ""
		}
		fmt.Printf("  %-22s %-10.4f  %-22s %-10.4f  %s%.4f%%\n",
			t.EntryTime.Format("2006-01-02 15:04"),
			t.EntryPrice,
			t.ExitTime.Format("2006-01-02 15:04"),
			t.ExitPrice,
			sign, t.PnLPct,
		)
	}

	fmt.Printf("\n══════════════════════════════════════════\n")
	fmt.Printf("  %s\n", r.Symbol)
	fmt.Printf("══════════════════════════════════════════\n")
	fmt.Printf("  Trades      : %d  (W:%d / L:%d)\n", total, r.WinCount, r.LossCount)
	fmt.Printf("  Win rate    : %.1f%%\n", winRate)
	fmt.Printf("  Total PnL   : %+.4f%%\n", r.TotalPnL)
	fmt.Printf("  Avg PnL     : %+.4f%%\n", avgPnL)
	fmt.Printf("  Max drawdown: %.4f%%\n", r.MaxDD)

	if r.OpenEntry != nil {
		fmt.Printf("  ⚠  Open position at end: entered %.4f @ %s\n",
			r.OpenEntry.EntryPrice, r.OpenEntry.EntryTime.Format("2006-01-02 15:04"))
	}

	if len(r.Trades) == 0 {
		return
	}
}

// ---------------------------------------------------------------------------
// Main
// ---------------------------------------------------------------------------

func main() {
	symbolsFlag := flag.String("symbols", "BTC/USD", "Comma-separated crypto symbols")
	startFlag := flag.String("start", "2024-01-01", "Start date YYYY-MM-DD")
	endFlag := flag.String("end", "2024-12-31", "End date YYYY-MM-DD")
	tfFlag := flag.String("tf", "1Min", "Timeframe (1Min, 5Min, 15Min, 1Hour, 1Day …)")
	locFlag := flag.String("loc", "us", "Alpaca crypto location (us or global)")
	flag.Parse()

	// _ = godotenv.Load()
	if err := godotenv.Load(); err != nil {
		log.Printf("WARN: No .env file found, using system env")
	}
	key := os.Getenv("ALPCA_API_KEY_ID")
	secret := os.Getenv("ALPCA_API_SECRET_KEY")
	if key == "" || secret == "" {
		log.Fatal("ALPCA_API_KEY_ID and ALPCA_API_SECRET_KEY must be set")
	}

	symbols := strings.Split(*symbolsFlag, ",")
	for i, s := range symbols {
		symbols[i] = strings.TrimSpace(s)
	}

	log.Printf("Fetching %s bars for %v  [%s → %s]", *tfFlag, symbols, *startFlag, *endFlag)

	barsBySymbol, err := fetchBars(key, secret, *locFlag, symbols, *tfFlag, *startFlag, *endFlag)
	if err != nil {
		log.Fatalf("fetchBars: %v", err)
	}

	// Process each symbol independently so HA / ATR / Alligator state is per-symbol.
	var allResults []*SymbolResult

	for _, sym := range symbols {
		bars, ok := barsBySymbol[sym]
		if !ok || len(bars) == 0 {
			log.Printf("[%s] no data returned", sym)
			continue
		}
		log.Printf("[%s] %d bars received", sym, len(bars))

		atr := data.NewATR(4)
		ha := data.NewHeikinAshi(atr)
		alligator := data.NewAlligator(0, 0, 0) // defaults: jaw=8, teeth=5, lips=3
		strat := strategy.NewS001(alligator)

		res := newSymbolResult(sym)
		var currentEntry *Trade

		for _, b := range bars {
			bar := toDataBar(sym, b)
			pair := ha.Compute(bar)
			sig := strat.Evaluate(pair)

			switch sig {
			case strategy.SignalBuy:
				if currentEntry == nil {
					currentEntry = &Trade{
						Symbol:     sym,
						EntryTime:  bar.Time,
						EntryPrice: bar.Close,
					}
				}

			case strategy.SignalSell:
				if currentEntry != nil {
					exitPrice := bar.Close
					pnlPct := (exitPrice/currentEntry.EntryPrice - 1) * 100
					t := Trade{
						Symbol:     sym,
						EntryTime:  currentEntry.EntryTime,
						EntryPrice: currentEntry.EntryPrice,
						ExitTime:   bar.Time,
						ExitPrice:  exitPrice,
						PnLPct:     pnlPct,
						PnL:        pnlPct, // stored as % for easy aggregation
					}
					res.record(t)
					currentEntry = nil
				}
			}
		}

		// Position still open at end of data.
		if currentEntry != nil {
			res.OpenEntry = currentEntry
		}

		res.print()
		allResults = append(allResults, res)
	}

	// Portfolio-level summary
	if len(allResults) > 1 {
		fmt.Printf("\n══════════════════════════════════════════\n")
		fmt.Printf("  PORTFOLIO SUMMARY\n")
		fmt.Printf("══════════════════════════════════════════\n")
		totalTrades, wins, losses := 0, 0, 0
		totalPnL := 0.0
		maxDD := 0.0
		for _, r := range allResults {
			totalTrades += r.WinCount + r.LossCount
			wins += r.WinCount
			losses += r.LossCount
			totalPnL += r.TotalPnL
			maxDD = math.Max(maxDD, r.MaxDD)
		}
		winRate := 0.0
		if totalTrades > 0 {
			winRate = float64(wins) / float64(totalTrades) * 100
		}
		fmt.Printf("  Symbols     : %s\n", strings.Join(symbols, ", "))
		fmt.Printf("  Total trades: %d  (W:%d / L:%d)\n", totalTrades, wins, losses)
		fmt.Printf("  Win rate    : %.1f%%\n", winRate)
		fmt.Printf("  Total PnL Σ : %+.4f%%\n", totalPnL)
		fmt.Printf("  Max drawdown: %.4f%%\n", maxDD)
		fmt.Println()
	}
}
