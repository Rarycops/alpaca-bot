// marketdata.go — Multi-timeframe in-memory bar store for S003.
//
// Three rings, one per resolution:
//   daily  → last 365 calendar days, 1-bar-per-day
//   hourly → last 30 calendar days,  1-bar-per-hour
//   minute → last 24 hours,          1-bar-per-minute
//
// Refresh rules (called by the ticker loop in the strategy):
//   Every minute  → append latest 1m bar, evict bars older than 24 h
//   Every hour    → check whether the newest hourly bar is present;
//                   if not, fetch it and append, evict bars older than 30 d
//   Every day     → same pattern for daily bars, evict bars older than 365 d

package data

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// Raw Alpaca bar (reused across all timeframes)
// ---------------------------------------------------------------------------

type alpacaBar struct {
	Time   time.Time `json:"t"`
	Open   float64   `json:"o"`
	High   float64   `json:"h"`
	Low    float64   `json:"l"`
	Close  float64   `json:"c"`
	Volume float64   `json:"v"`
}

type barsResponse struct {
	Bars          map[string][]alpacaBar `json:"bars"`
	NextPageToken *string                `json:"next_page_token"`
}

// ---------------------------------------------------------------------------
// SymbolStore — the three rings for a single symbol
// ---------------------------------------------------------------------------

type SymbolStore struct {
	Daily  []alpacaBar // up to 365 bars, 1D each
	Hourly []alpacaBar // up to 720 bars, 1H each  (30d × 24h)
	Minute []alpacaBar // up to 1440 bars, 1m each
}

// ---------------------------------------------------------------------------
// MarketStore — thread-safe store for all symbols
// ---------------------------------------------------------------------------

type MarketStore struct {
	mu      sync.RWMutex
	symbols []string
	data    map[string]*SymbolStore

	apiKey    string
	apiSecret string
	loc       string // "us" or "global" for the v1beta3 crypto endpoint

	httpClient *http.Client
}

func NewMarketStore(symbols []string, loc string) *MarketStore {
	return &MarketStore{
		symbols:    symbols,
		data:       make(map[string]*SymbolStore),
		apiKey:     os.Getenv("APCA_API_KEY_ID"),
		apiSecret:  os.Getenv("APCA_API_SECRET_KEY"),
		loc:        loc,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// ---------------------------------------------------------------------------
// Bootstrap — called once at startup to fill all three rings
// ---------------------------------------------------------------------------

func (m *MarketStore) Bootstrap() error {
	now := time.Now().UTC()

	// Daily: last 365 days
	dailyStart := now.AddDate(-1, 0, 0).Format(time.RFC3339)
	dailyEnd := now.Format(time.RFC3339)
	dailyBars, err := m.fetchBars("1Day", dailyStart, dailyEnd)
	if err != nil {
		return fmt.Errorf("bootstrap daily: %w", err)
	}

	// Hourly: last 30 days
	hourlyStart := now.AddDate(0, -1, 0).Format(time.RFC3339)
	hourlyBars, err := m.fetchBars("1Hour", hourlyStart, dailyEnd)
	if err != nil {
		return fmt.Errorf("bootstrap hourly: %w", err)
	}

	// Minute: last 24 hours
	minuteStart := now.Add(-24 * time.Hour).Format(time.RFC3339)
	minuteBars, err := m.fetchBars("1Min", minuteStart, dailyEnd)
	if err != nil {
		return fmt.Errorf("bootstrap minute: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, sym := range m.symbols {
		m.data[sym] = &SymbolStore{
			Daily:  dailyBars[sym],
			Hourly: hourlyBars[sym],
			Minute: minuteBars[sym],
		}
	}

	return nil
}

// ---------------------------------------------------------------------------
// Refresh methods — called by the ticker loop
// ---------------------------------------------------------------------------

// RefreshMinute appends any new 1m bars for the last 2 minutes (overlap guard)
// and evicts bars older than 24 h. Call every minute.
func (m *MarketStore) RefreshMinute() error {
	now := time.Now().UTC()
	start := now.Add(-2 * time.Minute).Format(time.RFC3339)
	end := now.Format(time.RFC3339)

	fresh, err := m.fetchBars("1Min", start, end)
	if err != nil {
		return fmt.Errorf("refresh minute: %w", err)
	}

	cutoff := now.Add(-24 * time.Hour)

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, sym := range m.symbols {
		store := m.data[sym]
		if store == nil {
			continue
		}
		store.Minute = appendAndEvict(store.Minute, fresh[sym], cutoff)
	}
	return nil
}

// RefreshHourly checks whether the last completed hour is already stored;
// if not it fetches and appends it, then evicts bars older than 30 d.
// Call every hour (or on every minute tick — the gap-check is cheap).
func (m *MarketStore) RefreshHourly() error {
	now := time.Now().UTC()
	// Last completed hour bucket
	lastHour := now.Truncate(time.Hour).Add(-time.Hour)

	m.mu.RLock()
	needFetch := false
	for _, sym := range m.symbols {
		store := m.data[sym]
		if store == nil || len(store.Hourly) == 0 {
			needFetch = true
			break
		}
		newest := store.Hourly[len(store.Hourly)-1].Time
		if newest.Before(lastHour) {
			needFetch = true
			break
		}
	}
	m.mu.RUnlock()

	if !needFetch {
		return nil
	}

	start := lastHour.Format(time.RFC3339)
	end := now.Format(time.RFC3339)
	fresh, err := m.fetchBars("1Hour", start, end)
	if err != nil {
		return fmt.Errorf("refresh hourly: %w", err)
	}

	cutoff := now.AddDate(0, -1, 0)

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, sym := range m.symbols {
		store := m.data[sym]
		if store == nil {
			continue
		}
		store.Hourly = appendAndEvict(store.Hourly, fresh[sym], cutoff)
	}
	return nil
}

// RefreshDaily checks whether today's completed daily bar is already stored;
// if not it fetches it, then evicts bars older than 365 d.
// Call every day (or on every minute tick — the gap-check is cheap).
func (m *MarketStore) RefreshDaily() error {
	now := time.Now().UTC()
	// Last completed day bucket (yesterday's date)
	yesterday := now.Truncate(24 * time.Hour).Add(-24 * time.Hour)

	m.mu.RLock()
	needFetch := false
	for _, sym := range m.symbols {
		store := m.data[sym]
		if store == nil || len(store.Daily) == 0 {
			needFetch = true
			break
		}
		newest := store.Daily[len(store.Daily)-1].Time
		if newest.Before(yesterday) {
			needFetch = true
			break
		}
	}
	m.mu.RUnlock()

	if !needFetch {
		return nil
	}

	start := yesterday.Format(time.RFC3339)
	end := now.Format(time.RFC3339)
	fresh, err := m.fetchBars("1Day", start, end)
	if err != nil {
		return fmt.Errorf("refresh daily: %w", err)
	}

	cutoff := now.AddDate(-1, 0, 0)

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, sym := range m.symbols {
		store := m.data[sym]
		if store == nil {
			continue
		}
		store.Daily = appendAndEvict(store.Daily, fresh[sym], cutoff)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Read accessor — returns a safe copy of a symbol's store
// ---------------------------------------------------------------------------

func (m *MarketStore) Get(symbol string) (SymbolStore, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.data[symbol]
	if !ok || s == nil {
		return SymbolStore{}, false
	}

	// Return a shallow copy so callers can iterate without holding the lock.
	cp := SymbolStore{
		Daily:  make([]alpacaBar, len(s.Daily)),
		Hourly: make([]alpacaBar, len(s.Hourly)),
		Minute: make([]alpacaBar, len(s.Minute)),
	}
	copy(cp.Daily, s.Daily)
	copy(cp.Hourly, s.Hourly)
	copy(cp.Minute, s.Minute)
	return cp, true
}

// ---------------------------------------------------------------------------
// StartRefreshLoop — spins up a single goroutine that drives all three rings
// ---------------------------------------------------------------------------

// StartRefreshLoop starts a background goroutine that fires every minute and
// refreshes whatever rings are due. Returns a stop channel: close it to halt.
func (m *MarketStore) StartRefreshLoop() chan struct{} {
	stop := make(chan struct{})

	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()

		for {
			select {
			case <-stop:
				return
			case t := <-ticker.C:
				// Always refresh minute ring
				if err := m.RefreshMinute(); err != nil {
					fmt.Printf("[MarketStore] minute refresh error: %v\n", err)
				}

				// Refresh hourly ring at the top of each hour
				if t.Minute() == 0 {
					if err := m.RefreshHourly(); err != nil {
						fmt.Printf("[MarketStore] hourly refresh error: %v\n", err)
					}
				}

				// Refresh daily ring at midnight UTC
				if t.Hour() == 0 && t.Minute() == 0 {
					if err := m.RefreshDaily(); err != nil {
						fmt.Printf("[MarketStore] daily refresh error: %v\n", err)
					}
				}
			}
		}
	}()

	return stop
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

// appendAndEvict merges new bars into existing slice (dedup by Time),
// then drops anything older than cutoff. Assumes both slices are sorted asc.
func appendAndEvict(existing, incoming []alpacaBar, cutoff time.Time) []alpacaBar {
	if len(incoming) == 0 {
		return evict(existing, cutoff)
	}

	// Find the insertion point — skip bars already present
	var lastTime time.Time
	if len(existing) > 0 {
		lastTime = existing[len(existing)-1].Time
	}

	for _, b := range incoming {
		if b.Time.After(lastTime) {
			existing = append(existing, b)
		}
	}

	return evict(existing, cutoff)
}

// evict removes bars from the front of the slice that are older than cutoff.
func evict(bars []alpacaBar, cutoff time.Time) []alpacaBar {
	i := 0
	for i < len(bars) && bars[i].Time.Before(cutoff) {
		i++
	}
	return bars[i:]
}

// ---------------------------------------------------------------------------
// fetchBars — adapted from your original, pages through the API
// ---------------------------------------------------------------------------

func (m *MarketStore) fetchBars(tf, start, end string) (map[string][]alpacaBar, error) {
	result := make(map[string][]alpacaBar)
	baseURL := fmt.Sprintf("https://data.alpaca.markets/v1beta3/crypto/%s/bars", m.loc)
	symbolParam := strings.Join(m.symbols, ",")

	var nextToken *string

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
		req.Header.Set("APCA-API-KEY-ID", m.apiKey)
		req.Header.Set("APCA-API-SECRET-KEY", m.apiSecret)

		resp, err := m.httpClient.Do(req)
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
