package server

import (
	"alpaca-bot/src/backtest"
	"alpaca-bot/src/data"
	"alpaca-bot/src/indicator"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"sort"
	"sync"
	"time"
)

//go:embed static
var staticFS embed.FS

// ── SSE broker ────────────────────────────────────────────────────────────────

type broker struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
}

func newBroker() *broker {
	return &broker{clients: make(map[chan []byte]struct{})}
}

func (b *broker) subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 8)
	b.mu.Lock()
	b.clients[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.clients, ch)
		close(ch)
		b.mu.Unlock()
	}
}

func (b *broker) publish(msg []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.clients {
		select {
		case ch <- msg:
		default: // drop if slow consumer
		}
	}
}

// ── Indicator config store ─────────────────────────────────────────────────────────

type indicatorConfig struct {
	ID     string                 `json:"id"`
	Name   string                 `json:"name"`
	Symbol string                 `json:"symbol"`
	TF     string                 `json:"tf"`
	Params map[string]interface{} `json:"params,omitempty"`
}

type indicatorStore struct {
	mu     sync.RWMutex
	items  map[string]*indicatorConfig
	cached map[string][]indicator.BarOutput // pre-computed results keyed by id
	nextID int
}

func newIndicatorStore() *indicatorStore {
	return &indicatorStore{
		items:  make(map[string]*indicatorConfig),
		cached: make(map[string][]indicator.BarOutput),
	}
}

func (s *indicatorStore) add(name, symbol, tf string, params map[string]interface{}) *indicatorConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Return existing entry for same name/symbol/tf (idempotent).
	for _, existing := range s.items {
		if existing.Name == name && existing.Symbol == symbol && existing.TF == tf {
			return existing
		}
	}
	s.nextID++
	cfg := &indicatorConfig{
		ID:     fmt.Sprintf("ind%d", s.nextID),
		Name:   name,
		Symbol: symbol,
		TF:     tf,
		Params: params,
	}
	s.items[cfg.ID] = cfg
	return cfg
}

func (s *indicatorStore) setResults(id string, results []indicator.BarOutput) {
	s.mu.Lock()
	s.cached[id] = results
	s.mu.Unlock()
}

func (s *indicatorStore) getResults(id string) ([]indicator.BarOutput, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.cached[id]
	return v, ok
}

func (s *indicatorStore) remove(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[id]; !ok {
		return false
	}
	delete(s.items, id)
	delete(s.cached, id)
	return true
}

func (s *indicatorStore) list() []*indicatorConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*indicatorConfig, 0, len(s.items))
	for _, v := range s.items {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *indicatorStore) get(id string) (*indicatorConfig, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.items[id]
	return v, ok
}

// ── Server ────────────────────────────────────────────────────────────────────

// tfDurations maps timeframe strings to Go durations for period-boundary
// computation (must stay in sync with data.tfBarDurations).
var tfDurations = map[string]time.Duration{
	"1Min":  time.Minute,
	"5Min":  5 * time.Minute,
	"15Min": 15 * time.Minute,
	"1Hour": time.Hour,
	"4Hour": 4 * time.Hour,
	"1Day":  24 * time.Hour,
	"1Week": 7 * 24 * time.Hour,
}

func floorToTF(t time.Time, tf string) time.Time {
	d, ok := tfDurations[tf]
	if !ok {
		return t.UTC().Truncate(time.Hour)
	}
	return t.UTC().Truncate(d)
}

type Server struct {
	store    *data.Store
	broker   *broker
	liveMu   sync.Mutex
	liveBars map[string]data.Bar // key: "symbol::tf"
	indStore *indicatorStore
}

func New(store *data.Store) *Server {
	return &Server{
		store:    store,
		broker:   newBroker(),
		liveBars: make(map[string]data.Bar),
		indStore: newIndicatorStore(),
	}
}

// InitLiveBar seeds the live bar for a symbol+tf with a known partial bar
// (e.g. fetched at startup).  Subsequent Broadcast calls will update it.
func (s *Server) InitLiveBar(symbol, tf string, bar data.Bar) {
	s.liveMu.Lock()
	s.liveBars[symbol+"::"+tf] = bar
	s.liveMu.Unlock()
}

// Broadcast updates the in-progress bar for symbol+tf and sends the full
// OHLCV to all connected SSE clients.
func (s *Server) Broadcast(symbol, tf string, price float64, t time.Time) {
	barTime := floorToTF(t, tf)

	s.liveMu.Lock()
	key := symbol + "::" + tf
	bar, exists := s.liveBars[key]
	if !exists || bar.Time != barTime {
		// New period or first tick ever — open a fresh bar.
		bar = data.Bar{
			Symbol: symbol,
			Time:   barTime,
			Open:   price,
			High:   price,
			Low:    price,
			Close:  price,
		}
	} else {
		bar.Close = price
		if price > bar.High {
			bar.High = price
		}
		if price < bar.Low {
			bar.Low = price
		}
	}
	s.liveBars[key] = bar
	s.liveMu.Unlock()

	msg, err := json.Marshal(map[string]interface{}{
		"symbol": symbol,
		"tf":     tf,
		"time":   bar.Time.Unix(),
		"open":   bar.Open,
		"high":   bar.High,
		"low":    bar.Low,
		"close":  bar.Close,
		"volume": bar.Volume,
		"price":  price,
	})
	if err != nil {
		return
	}
	s.broker.publish(msg)
}

func (s *Server) ListenAndServe(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/bars", barsHandler(s.store))
	mux.HandleFunc("/api/available", availableHandler(s.store))
	mux.HandleFunc("/api/habars", haBarsHandler(s.store))
	mux.HandleFunc("/api/live", s.liveHandler())
	// Indicator management (method-qualified routes, Go 1.22+)
	mux.HandleFunc("GET /api/indicators/available", indicatorsAvailableHandler())
	mux.HandleFunc("GET /api/indicators", indicatorsListHandler(s.indStore))
	mux.HandleFunc("POST /api/indicators", indicatorsActivateHandler(s.indStore, s.store))
	mux.HandleFunc("DELETE /api/indicators", indicatorsDeactivateHandler(s.indStore))
	mux.HandleFunc("GET /api/indicators/results", indicatorsResultsHandler(s.indStore, s.store))
	// Backtest
	mux.HandleFunc("GET /api/backtest/strategies", backtestStrategiesHandler())
	mux.HandleFunc("POST /api/backtest/run", backtestRunHandler(s.store))

	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return err
	}
	mux.Handle("/", http.FileServer(http.FS(sub)))

	log.Printf("Chart server → http://localhost%s", addr)
	return http.ListenAndServe(addr, mux)
}

// ── Handlers ──────────────────────────────────────────────────────────────────

type barJSON struct {
	Time   int64   `json:"time"`
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume float64 `json:"volume"`
}

func barsHandler(store *data.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		symbol := r.URL.Query().Get("symbol")
		tf := r.URL.Query().Get("tf")
		if symbol == "" || tf == "" {
			http.Error(w, "missing symbol or tf", http.StatusBadRequest)
			return
		}
		bars, ok := store.Get(symbol, tf)
		if !ok {
			http.Error(w, "no data for symbol/tf", http.StatusNotFound)
			return
		}
		resp := make([]barJSON, len(bars))
		for i, b := range bars {
			resp[i] = barJSON{
				Time:   b.Time.Unix(),
				Open:   b.Open,
				High:   b.High,
				Low:    b.Low,
				Close:  b.Close,
				Volume: b.Volume,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}
}

func availableHandler(store *data.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		symbol := r.URL.Query().Get("symbol")
		if symbol == "" {
			http.Error(w, "missing symbol", http.StatusBadRequest)
			return
		}
		tfs := store.AvailableTFs(symbol)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(tfs)
	}
}

// haBarsHandler computes Heikin-Ashi bars on the fly from stored raw bars.
func haBarsHandler(store *data.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		symbol := r.URL.Query().Get("symbol")
		tf := r.URL.Query().Get("tf")
		if symbol == "" || tf == "" {
			http.Error(w, "missing symbol or tf", http.StatusBadRequest)
			return
		}
		bars, ok := store.Get(symbol, tf)
		if !ok {
			http.Error(w, "no data for symbol/tf", http.StatusNotFound)
			return
		}
		haBars := indicator.ComputeHABars(bars)
		resp := make([]barJSON, len(haBars))
		for i, b := range haBars {
			resp[i] = barJSON{
				Time:   b.Time.Unix(),
				Open:   b.Open,
				High:   b.High,
				Low:    b.Low,
				Close:  b.Close,
				Volume: b.Volume,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}
}

// liveHandler streams real-time price ticks via Server-Sent Events.
func (s *Server) liveHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		ch, unsub := s.broker.subscribe()
		defer unsub()

		for {
			select {
			case msg, open := <-ch:
				if !open {
					return
				}
				fmt.Fprintf(w, "data: %s\n\n", msg)
				flusher.Flush()
			case <-r.Context().Done():
				return
			}
		}
	}
}

// ── Indicator management handlers ─────────────────────────────────────────────

// GET /api/indicators/available — list all registered indicator names.
func indicatorsAvailableHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(indicator.Available())
	}
}

// GET /api/indicators — list active indicator configurations.
func indicatorsListHandler(store *indicatorStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(store.list())
	}
}

// POST /api/indicators — activate an indicator.
//
// Request body (JSON):
//
//	{ "name": "lorentzian", "symbol": "BTC/USD", "tf": "1Hour",
//	  "params": { "neighborsCount": 8 } }
//
// Response: { "id": "ind1" }
// The full result series is computed synchronously and cached; subsequent
// GET /api/indicators/results calls return instantly from cache.
func indicatorsActivateHandler(store *indicatorStore, barStore *data.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name   string                 `json:"name"`
			Symbol string                 `json:"symbol"`
			TF     string                 `json:"tf"`
			Params map[string]interface{} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
		if body.Name == "" || body.Symbol == "" || body.TF == "" {
			http.Error(w, "name, symbol and tf are required", http.StatusBadRequest)
			return
		}
		h, err := indicator.Create(body.Name, body.Params)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		bars, ok := barStore.Get(body.Symbol, body.TF)
		if !ok {
			http.Error(w, "no bar data for symbol/tf", http.StatusNotFound)
			return
		}
		// Compute results synchronously and cache them so GET /results is instant.
		results := indicator.RunBars(h, bars)
		cfg := store.add(body.Name, body.Symbol, body.TF, body.Params)
		store.setResults(cfg.ID, results)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"id": cfg.ID})
	}
}

// DELETE /api/indicators?id=ind1 — deactivate an indicator.
func indicatorsDeactivateHandler(store *indicatorStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		if id == "" {
			http.Error(w, "missing id", http.StatusBadRequest)
			return
		}
		if !store.remove(id) {
			http.Error(w, "indicator not found", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// GET /api/indicators/results?id=ind1 — return pre-computed indicator results
// from cache (populated when the indicator was activated).
func indicatorsResultsHandler(indStore *indicatorStore, barStore *data.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		if id == "" {
			http.Error(w, "missing id", http.StatusBadRequest)
			return
		}
		if _, ok := indStore.get(id); !ok {
			http.Error(w, "indicator not found", http.StatusNotFound)
			return
		}
		results, ok := indStore.getResults(id)
		if !ok {
			results = []indicator.BarOutput{}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(results)
	}
}

// GET /api/backtest/strategies — list available strategy names.
func backtestStrategiesHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(backtest.AvailableStrategies())
	}
}

// POST /api/backtest/run — run a backtest.
// Body: {"strategy":"lorentzian","symbol":"BTC/USD","tf":"1Hour","params":{}}
func backtestRunHandler(store *data.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Strategy  string                 `json:"strategy"`
			Symbol    string                 `json:"symbol"`
			TF        string                 `json:"tf"`
			Params    map[string]interface{} `json:"params"`
			StartDate string                 `json:"startDate"` // "YYYY-MM-DD", optional
			EndDate   string                 `json:"endDate"`   // "YYYY-MM-DD", optional
			// Engine config
			Capital    float64 `json:"capital"`    // initial capital, default 10000
			Commission float64 `json:"commission"` // fraction, e.g. 0.001
			Slippage   float64 `json:"slippage"`   // fraction, e.g. 0.0005
			FillOnHA   bool    `json:"fillOnHA"`   // fill at HA open prices
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.Strategy == "" || req.Symbol == "" || req.TF == "" {
			http.Error(w, "strategy, symbol and tf required", http.StatusBadRequest)
			return
		}
		bars, ok := store.Get(req.Symbol, req.TF)
		if !ok {
			http.Error(w, "no data for symbol/tf", http.StatusNotFound)
			return
		}
		// Filter bars to the requested date range.
		const dateFmt = "2006-01-02"
		if req.StartDate != "" {
			if t, err := time.Parse(dateFmt, req.StartDate); err == nil {
				filtered := bars[:0]
				for _, b := range bars {
					if !b.Time.Before(t) {
						filtered = append(filtered, b)
					}
				}
				bars = filtered
			}
		}
		if req.EndDate != "" {
			if t, err := time.Parse(dateFmt, req.EndDate); err == nil {
				end := t.Add(24 * time.Hour) // inclusive of the end day
				filtered := bars[:0]
				for _, b := range bars {
					if b.Time.Before(end) {
						filtered = append(filtered, b)
					}
				}
				bars = filtered
			}
		}
		if len(bars) == 0 {
			http.Error(w, "no bars in selected date range", http.StatusBadRequest)
			return
		}
		strat, ok := backtest.CreateStrategy(req.Strategy, req.Params)
		if !ok {
			http.Error(w, "unknown strategy: "+req.Strategy, http.StatusBadRequest)
			return
		}
		cfg := &backtest.Config{
			InitialCapital: 10000,
			Commission:     0.001,
			Slippage:       0.0005,
			FillOnHA:       req.FillOnHA,
		}
		if req.Capital > 0 {
			cfg.InitialCapital = req.Capital
		}
		if req.Commission > 0 {
			cfg.Commission = req.Commission
		}
		if req.Slippage >= 0 {
			cfg.Slippage = req.Slippage
		}
		stats := backtest.Run(strat, bars, cfg)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(stats)
	}
}
