package strategy

import (
	"alpaca-bot/src/data"
	"sync"
)

// Signal represents a trading action.
type Signal int

const (
	SignalNone Signal = iota
	SignalBuy
	SignalSell
)

// Strategy is the interface every strategy must implement.
type Strategy interface {
	Evaluate(pair data.BarPair) Signal
	InPosition(sym string) bool
}

// BaseStrategy handles position tracking so concrete strategies
// only need to implement entry/exit logic.
type BaseStrategy struct {
	mu         sync.Mutex
	inPosition map[string]bool
}

func NewBaseStrategy() BaseStrategy {
	return BaseStrategy{
		inPosition: make(map[string]bool),
	}
}

func (b *BaseStrategy) SetPosition(sym string, val bool) {
	b.inPosition[sym] = val
}

func (b *BaseStrategy) InPosition(sym string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.inPosition[sym]
}
