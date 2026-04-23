package data

import "sync"

// Store is a thread-safe in-memory cache of historical bars.
// Bars are keyed by symbol and timeframe (e.g. "BTC/USD", "1Hour").
type Store struct {
	mu   sync.RWMutex
	bars map[string][]Bar // key: "SYMBOL::TF"
}

func NewStore() *Store {
	return &Store{bars: make(map[string][]Bar)}
}

func storeKey(symbol, tf string) string {
	return symbol + "::" + tf
}

// Set stores bars for the given symbol and timeframe, replacing any existing data.
func (s *Store) Set(symbol, tf string, bars []Bar) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bars[storeKey(symbol, tf)] = bars
}

// Get retrieves bars for the given symbol and timeframe.
func (s *Store) Get(symbol, tf string) ([]Bar, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bars, ok := s.bars[storeKey(symbol, tf)]
	return bars, ok
}

// AvailableTFs returns the timeframes loaded for a given symbol.
func (s *Store) AvailableTFs(symbol string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	prefix := symbol + "::"
	tfs := make([]string, 0)
	for k := range s.bars {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			tfs = append(tfs, k[len(prefix):])
		}
	}
	return tfs
}
