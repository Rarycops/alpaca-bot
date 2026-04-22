package main

import (
	"alpaca-bot/src/data"
	strategy "alpaca-bot/src/strategies"
	trade "alpaca-bot/src/trading"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/alpacahq/alpaca-trade-api-go/v3/alpaca"
	"github.com/joho/godotenv"
)

const (
	// tradeRiskPct is the fraction of available buying power to spend per order.
	// 0.01 = 1 %
	tradeRiskPct = 0.01
)

func main() {
	if err := godotenv.Load(); err != nil {
		log.Printf("WARN: No .env file found, using system env")
	}

	// VARIABLES FROM OS
	location := os.Getenv("LOCATION")
	key := os.Getenv("ALPCA_API_KEY_ID")
	secret := os.Getenv("ALPCA_API_SECRET_KEY")
	mode := os.Getenv("ALPACA_MODE")
	rawCryptoSymbols := os.Getenv("SYMBOLS")

	var symbols []string
	if err := json.Unmarshal([]byte(rawCryptoSymbols), &symbols); err != nil {
		log.Fatalf("invalid SYMBOLS format: %v", err)
	}

	// INIT
	data.Init(strings.ToLowerSpecial(unicode.TurkishCase, mode))

	// SETUP STREAM
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// START DATA STREAM
	s := data.New(key, secret, location)
	go s.Start(ctx, symbols)

	// SET ATTRIBUTES
	atr := data.NewATR(4)
	ha := data.NewHeikinAshi(atr)
	strat := strategy.NewS001()

	// START TRADER
	trader := trade.NewTrader(&alpaca.ClientOpts{
		APIKey:    key,
		APISecret: secret,
		BaseURL:   data.BaseURL(),
	})
	log.Printf("[TRADER] mode=%s base=%s", mode, data.BaseURL())

	for {
		select {
		case <-ctx.Done():
			log.Println("Shutdown complete.")
			return

		case bar := <-s.Bars:
			pair := ha.Compute(bar)
			inpos := strat.InPosition(pair.HA.Symbol)
			sig := strat.Evaluate(pair)

			switch sig {
			case strategy.SignalBuy:
				log.Printf("[%s] BUY  @ %.4f", pair.HA.Symbol, pair.Raw.Close)
				go executeBuy(trader, pair.HA.Symbol, pair.Raw.Close)

			case strategy.SignalSell:
				log.Printf("[%s] SELL @ %.4f", pair.HA.Symbol, pair.Raw.Close)
				go executeSell(trader, pair.HA.Symbol)

			case strategy.SignalNone:
				// nothing
			}
			printBar(bar, pair, inpos, sig)
		}
	}
}

// executeBuy fetches current buying power, sizes the order at tradeRiskPct,
// then places a market buy using notional (USD amount) so we don't need to
// calculate qty manually.
func executeBuy(trader *trade.Trader, symbol string, price float64) {
	acct, err := trader.GetAccount()
	if err != nil {
		log.Printf("[BUY ERROR] could not fetch account: %v", err)
		return
	}

	buyingPower, _ := acct.NonMarginBuyingPower.Float64()
	notional := buyingPower * tradeRiskPct

	log.Printf("\033[34m[BUY] %s  price~%.4f  buyingPower=%.2f  notional=%.2f (%.0f%%)\033[0m",
		symbol, price, buyingPower, notional, tradeRiskPct*100)

	result, err := trader.BuyNotional(symbol, notional)
	if err != nil {
		log.Printf("[BUY ERROR] %s: %v", symbol, err)
		return
	}
	log.Printf("\033[34m[BUY OK] %s  order=%s  status=%s  notional=%.2f\033[0m",
		symbol, result.ID, result.Status, notional)

	// wait for the order to be filled before returning
	if !waitForFill(trader, result.ID) {
		log.Printf("\033[33m[BUY WARN] %s  order %s did not confirm as filled\033[0m", symbol, result.ID)
	}
}

// executeSell closes the full open position for the symbol.
func executeSell(trader *trade.Trader, symbol string) {
	pos, err := trader.GetPosition(symbol)
	if err != nil {
		log.Printf("[SELL ERROR] could not fetch position for %s: %v", symbol, err)
		return
	}

	qty, _ := pos.Qty.Float64()
	if qty <= 0 {
		log.Printf("[SELL SKIP] %s  no open position to sell", symbol)
		return
	}

	log.Printf("[SELL] %s  qty=%.8f", symbol, qty)

	result, err := trader.SellMarket(symbol, qty)
	if err != nil {
		log.Printf("[SELL ERROR] %s: %v", symbol, err)
		return
	}
	log.Printf("[SELL OK] %s  order=%s  status=%s  qty=%.8f",
		symbol, result.ID, result.Status, qty)
}

func waitForFill(trader *trade.Trader, orderID string) bool {
	for range 10 { // poll up to 10 times
		time.Sleep(2 * time.Second)
		order, err := trader.GetOrder(orderID)
		if err != nil {
			log.Printf("[WAIT] error polling order %s: %v", orderID, err)
			return false
		}
		if order.Status == "filled" {
			return true
		}
		log.Printf("[WAIT] order %s status=%s", orderID, order.Status)
	}
	return false
}

func printBar(bar data.Bar, pair data.BarPair, inpos bool, sig strategy.Signal) {
	h := pair.HA

	rawTrend, rawColor := "→", "\033[33m"
	if bar.Close > bar.Open {
		rawTrend, rawColor = "↗", "\033[32m"
	} else if bar.Close < bar.Open {
		rawTrend, rawColor = "↘", "\033[31m"
	}

	haTrend, haColor := "↘", "\033[31m"
	if h.Bullish {
		haTrend, haColor = "↗", "\033[32m"
	}

	strsig := "NaN"
	if sig == 1 {
		strsig = "\033[32mBUY\033[0m"
	} else if sig == 2 {
		strsig = "\033[31mSELL\033[0m"
	}

	wickFlags := ""
	if h.NoLower {
		wickFlags += " ▲NL"
	}
	if h.NoUpper {
		wickFlags += " ▼NU"
	}

	atrLabel := fmt.Sprintf("%.2f", (pair.ATR/pair.Raw.Close)*100)
	if pair.ATR == 0 {
		atrLabel = "warm-up"
	}

	reset := "\033[0m"

	log.Printf(
		"╔══ %s  %s  %s[BAR %s]%s  %s[HA %s]%s  ATR:%-8s STR:%.0f%%%s\n",
		bar.Symbol, bar.Time.Format("15:04"),
		rawColor, rawTrend, reset,
		haColor, haTrend, reset,
		atrLabel, h.Strength*100, wickFlags,
	)
	log.Printf(
		"║ [BAR]  O:%-10.4f H:%-10.4f L:%-10.4f C:%-10.4f V:%-6.4f VWAP:%-10.4f N:%-6d\n",
		bar.Open, bar.High, bar.Low, bar.Close, bar.Volume, bar.VWAP, bar.Trades,
	)
	log.Printf(
		"║ [HA]   O:%-10.4f H:%-10.4f L:%-10.4f C:%-10.4f V:%-10.4f\n",
		h.Open, h.High, h.Low, h.Close, h.Volume,
	)
	log.Print("║\n")
	// --- diagnostic: log every input to Evaluate ---
	log.Printf("║ [EVAL] inPos=%v  ha.Bullish=%v  ha.NoLower=%v  ha.NoUpper=%v  ATR=%.4f  Close=%.4f  atrPct=%.6f%%\n",
		inpos,
		pair.HA.Bullish,
		pair.HA.NoLower,
		pair.HA.NoUpper,
		pair.ATR,
		pair.Raw.Close,
		(pair.ATR/pair.Raw.Close)*100,
	)
	// --- diagnostic: log what signal came out ---
	log.Printf("║ [SIGNAL] signal=%v\n", strsig)
	log.Printf("╚══\n\n")
}
