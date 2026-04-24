package backtest

import "alpaca-bot/src/data"

// ── Strategy registry ─────────────────────────────────────────────────────────

type StrategyFactory func(params map[string]interface{}) Strategy

var stratFactories = map[string]StrategyFactory{}

func RegisterStrategy(name string, f StrategyFactory) { stratFactories[name] = f }

func AvailableStrategies() []string {
	names := make([]string, 0, len(stratFactories))
	for k := range stratFactories {
		names = append(names, k)
	}
	return names
}

func CreateStrategy(name string, params map[string]interface{}) (Strategy, bool) {
	f, ok := stratFactories[name]
	if !ok {
		return nil, false
	}
	if params == nil {
		params = map[string]interface{}{}
	}
	return f(params), true
}

// Ensure data import is used by Strategy interface referencing data.Bar.
var _ Strategy = (*noopStrategy)(nil)

type noopStrategy struct{}

func (s *noopStrategy) Name() string          { return "" }
func (s *noopStrategy) Reset()                {}
func (s *noopStrategy) Next(_ data.Bar) Order { return Order{Signal: Hold} }
