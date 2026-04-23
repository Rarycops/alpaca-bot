package indicator

import (
	"alpaca-bot/src/data"
	"fmt"
	"sort"
)

// Signal is the directional prediction shared by all indicators.
type Signal int

const (
	Neutral Signal = 0
	Long    Signal = 1
	Short   Signal = -1
)

// Output is the common result type every indicator returns.
type Output struct {
	Signal Signal             `json:"signal"`
	Values map[string]float64 `json:"values,omitempty"`
}

// Handler is the interface all indicators must implement.
// Each instance is scoped to a single symbol+tf; bars must arrive in
// chronological order.
type Handler interface {
	Name() string
	Update(bar data.Bar) Output // stateful; advances internal state
	Reset()                     // clears all accumulated state
}

// Factory creates a fresh Handler from an optional params map.
// Unrecognised keys are silently ignored.
type Factory func(params map[string]interface{}) (Handler, error)

var factories = map[string]Factory{}

// Register makes an indicator available by name.
// Call from init() in each indicator's source file.
func Register(name string, f Factory) {
	factories[name] = f
}

// Create instantiates a registered indicator by name.
func Create(name string, params map[string]interface{}) (Handler, error) {
	f, ok := factories[name]
	if !ok {
		return nil, fmt.Errorf("indicator %q not registered (available: %v)", name, Available())
	}
	if params == nil {
		params = map[string]interface{}{}
	}
	return f(params)
}

// Available returns the sorted list of registered indicator names.
func Available() []string {
	names := make([]string, 0, len(factories))
	for k := range factories {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
