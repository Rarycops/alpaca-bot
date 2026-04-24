package data

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata"
)

// FetchCurrentPrice fetches the latest trade price for a single crypto symbol
// from Alpaca's snapshot endpoint.  Credentials are read from the environment.
func FetchCurrentPrice(symbol string) (float64, time.Time, error) {
	client := marketdata.NewClient(marketdata.ClientOpts{
		APIKey:    os.Getenv("ALPCA_API_KEY_ID"),
		APISecret: os.Getenv("ALPCA_API_SECRET_KEY"),
	})
	snaps, err := client.GetCryptoSnapshots([]string{symbol}, marketdata.GetCryptoSnapshotRequest{
		CryptoFeed: marketdata.US,
	})
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("FetchCurrentPrice: %w", err)
	}
	snap, ok := snaps[symbol]
	if !ok || snap.LatestTrade == nil {
		return 0, time.Time{}, fmt.Errorf("FetchCurrentPrice: no snapshot for %s", symbol)
	}
	return snap.LatestTrade.Price, snap.LatestTrade.Timestamp, nil
}

// FetchCryptoBars retrieves historical bars for one or more crypto symbols from
// Alpaca's v1beta3 data API.
//
// Credentials are read from the environment:
//
//	ALPCA_API_KEY_ID
//	ALPCA_API_SECRET_KEY
//
// The timeframe is a marketdata.TimeFrame value; use ParseTimeFrame to build
// one from a string (e.g. "1Min", "5Min", "1Hour", "1Day").
//
// Bars are returned sorted ascending by time and mapped by symbol.
func FetchCryptoBars(
	symbols []string,
	start, end time.Time,
	tf marketdata.TimeFrame,
) (map[string][]Bar, error) {
	client := marketdata.NewClient(marketdata.ClientOpts{
		APIKey:    os.Getenv("ALPCA_API_KEY_ID"),
		APISecret: os.Getenv("ALPCA_API_SECRET_KEY"),
	})

	req := marketdata.GetCryptoBarsRequest{
		TimeFrame:  tf,
		Start:      start,
		End:        end,
		CryptoFeed: marketdata.US,
		Sort:       marketdata.SortAsc,
	}

	raw, err := client.GetCryptoMultiBars(symbols, req)
	if err != nil {
		return nil, fmt.Errorf("FetchCryptoBars: %w", err)
	}

	result := make(map[string][]Bar, len(raw))
	for sym, bars := range raw {
		out := make([]Bar, 0, len(bars))
		seen := make(map[int64]bool, len(bars))
		for _, b := range bars {
			ts := b.Timestamp.Unix()
			if seen[ts] {
				continue
			}
			seen[ts] = true
			out = append(out, Bar{
				Symbol: sym,
				Time:   b.Timestamp,
				Open:   b.Open,
				High:   b.High,
				Low:    b.Low,
				Close:  b.Close,
				Volume: b.Volume,
				VWAP:   b.VWAP,
				Trades: int(b.TradeCount),
			})
		}
		// Guarantee ascending order regardless of API pagination order.
		sort.Slice(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
		result[sym] = out
	}
	return result, nil
}

// ParseTimeFrame converts a human-readable timeframe string into a
// marketdata.TimeFrame.  The expected format is a positive integer followed by
// a unit (case-insensitive):
//
//	"1Min"  → 1-minute bars
//	"5Min"  → 5-minute bars
//	"1Hour" → 1-hour bars
//	"4Hour" → 4-hour bars
//	"1Day"  → daily bars
//	"1Week" → weekly bars
//	"1Month"→ monthly bars
func ParseTimeFrame(s string) (marketdata.TimeFrame, error) {
	s = strings.TrimSpace(s)

	// Split leading digits from trailing unit.
	i := 0
	for i < len(s) && unicode.IsDigit(rune(s[i])) {
		i++
	}
	if i == 0 || i == len(s) {
		return marketdata.TimeFrame{}, fmt.Errorf("ParseTimeFrame: invalid format %q (expected e.g. \"1Min\", \"4Hour\")", s)
	}

	n, err := strconv.Atoi(s[:i])
	if err != nil || n <= 0 {
		return marketdata.TimeFrame{}, fmt.Errorf("ParseTimeFrame: invalid multiplier in %q", s)
	}

	unit := strings.ToLower(s[i:])
	switch unit {
	case "min":
		return marketdata.NewTimeFrame(n, marketdata.Min), nil
	case "hour":
		return marketdata.NewTimeFrame(n, marketdata.Hour), nil
	case "day":
		return marketdata.NewTimeFrame(n, marketdata.Day), nil
	case "week":
		return marketdata.NewTimeFrame(n, marketdata.Week), nil
	case "month":
		return marketdata.NewTimeFrame(n, marketdata.Month), nil
	default:
		return marketdata.TimeFrame{}, fmt.Errorf("ParseTimeFrame: unknown unit %q in %q (valid: Min, Hour, Day, Week, Month)", s[i:], s)
	}
}

// tfBarDurations maps timeframe strings to Go durations for period-boundary
// computation via time.Truncate.
var tfBarDurations = map[string]time.Duration{
	"1Min":  time.Minute,
	"5Min":  5 * time.Minute,
	"15Min": 15 * time.Minute,
	"1Hour": time.Hour,
	"4Hour": 4 * time.Hour,
	"1Day":  24 * time.Hour,
	"1Week": 7 * 24 * time.Hour,
}

// FetchStockBars retrieves historical bars for one or more stock symbols from
// Alpaca's v2 market data API.  Credentials are required (set ALPCA_API_KEY_ID
// and ALPCA_API_SECRET_KEY).  Use feed "iex" for free-tier access or "sip" for
// full consolidated feed (requires subscription).
//
// Bars are returned sorted ascending by time and mapped by symbol.
func FetchStockBars(
	symbols []string,
	start, end time.Time,
	tf marketdata.TimeFrame,
	feed marketdata.Feed,
) (map[string][]Bar, error) {
	client := marketdata.NewClient(marketdata.ClientOpts{
		APIKey:    os.Getenv("ALPCA_API_KEY_ID"),
		APISecret: os.Getenv("ALPCA_API_SECRET_KEY"),
	})

	req := marketdata.GetBarsRequest{
		TimeFrame: tf,
		Start:     start,
		End:       end,
		Feed:      feed,
		Sort:      marketdata.SortAsc,
	}

	raw, err := client.GetMultiBars(symbols, req)
	if err != nil {
		return nil, fmt.Errorf("FetchStockBars: %w", err)
	}

	result := make(map[string][]Bar, len(raw))
	for sym, bars := range raw {
		out := make([]Bar, 0, len(bars))
		seen := make(map[int64]bool, len(bars))
		for _, b := range bars {
			ts := b.Timestamp.Unix()
			if seen[ts] {
				continue
			}
			seen[ts] = true
			out = append(out, Bar{
				Symbol: sym,
				Time:   b.Timestamp,
				Open:   b.Open,
				High:   b.High,
				Low:    b.Low,
				Close:  b.Close,
				Volume: float64(b.Volume),
				VWAP:   b.VWAP,
				Trades: int(b.TradeCount),
			})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
		result[sym] = out
	}
	return result, nil
}

// FetchCurrentBar returns the in-progress bar for the given symbol and
// timeframe string (e.g. "1Hour").  It requests bars from the start of the
// current UTC-truncated period to now.
//
// Returns (bar, true, nil) when a bar exists, (zero, false, nil) when none
// (e.g. outside market hours), and (zero, false, err) on API failure.
func FetchCurrentBar(symbol, tfStr string) (Bar, bool, error) {
	d, ok := tfBarDurations[tfStr]
	if !ok {
		return Bar{}, false, fmt.Errorf("FetchCurrentBar: unknown timeframe %q", tfStr)
	}
	tf, err := ParseTimeFrame(tfStr)
	if err != nil {
		return Bar{}, false, err
	}
	now := time.Now().UTC()
	barStart := now.Truncate(d)

	result, err := FetchCryptoBars([]string{symbol}, barStart, now, tf)
	if err != nil {
		return Bar{}, false, fmt.Errorf("FetchCurrentBar: %w", err)
	}
	bars, hasKey := result[symbol]
	if !hasKey || len(bars) == 0 {
		return Bar{}, false, nil
	}
	return bars[0], true, nil
}
