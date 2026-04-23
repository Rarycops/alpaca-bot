package data

import "time"

// Bar represents a single OHLCV bar for a symbol.
type Bar struct {
	Symbol string
	Time   time.Time
	Open   float64
	High   float64
	Low    float64
	Close  float64
	Volume float64
	VWAP   float64
	Trades int
}
