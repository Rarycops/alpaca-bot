package main

import (
	"alpaca-bot/src/data"
	"alpaca-bot/src/server"
	"log"
	"time"

	"github.com/joho/godotenv"
)

func main() {
	if err := godotenv.Load(); err != nil {
		log.Printf("WARN: No .env file found, using system env")
	}

	symbols := []string{"BTC/USD"}
	tfStr := "1Hour"
	tf, err := data.ParseTimeFrame(tfStr)
	if err != nil {
		log.Fatalf("ParseTimeFrame: %v", err)
	}

	end := time.Now().UTC()
	start := end.AddDate(-2, 0, 0)

	log.Printf("Fetching %s bars for %v  [%s → %s]", tfStr, symbols, start.Format("2006-01-02"), end.Format("2006-01-02"))

	barsBySymbol, err := data.FetchCryptoBars(symbols, start, end, tf)
	if err != nil {
		log.Fatalf("FetchCryptoBars: %v", err)
	}

	store := data.NewStore()
	for sym, bars := range barsBySymbol {
		log.Printf("[%s] %d bars loaded", sym, len(bars))
		store.Set(sym, "1Hour", bars)
	}

	srv := server.New(store)

	// Seed the live bar with the actual in-progress bar from Alpaca so the
	// chart shows the real open/high/low from the start of the current period.
	for _, sym := range symbols {
		if bar, ok, err := data.FetchCurrentBar(sym, tfStr); err != nil {
			log.Printf("WARN FetchCurrentBar [%s]: %v", sym, err)
		} else if ok {
			log.Printf("[%s] current bar: O=%.2f H=%.2f L=%.2f C=%.2f", sym, bar.Open, bar.High, bar.Low, bar.Close)
			srv.InitLiveBar(sym, tfStr, bar)
		}
	}

	// Background goroutine: fetch current price every second and broadcast to UI.
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for range ticker.C {
			price, _, err := data.FetchCurrentPrice(symbols[0])
			if err != nil {
				log.Printf("FetchCurrentPrice: %v", err)
				continue
			}
			// Use the local clock for bar-period computation so a lagging
			// trade timestamp never maps to the wrong (previous) period.
			srv.Broadcast(symbols[0], tfStr, price, time.Now().UTC())
		}
	}()

	log.Fatal(srv.ListenAndServe(":8080"))
}
