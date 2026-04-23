package indicator

import "alpaca-bot/src/data"

// BarOutput pairs a bar's Unix timestamp with the indicator output for that bar.
type BarOutput struct {
	Time   int64  `json:"time"`
	Output Output `json:"output"`
}

// RunBars replays bars through a Handler (which must be freshly created or
// Reset) and returns one BarOutput per bar.
func RunBars(h Handler, bars []data.Bar) []BarOutput {
	out := make([]BarOutput, len(bars))
	for i, b := range bars {
		out[i] = BarOutput{
			Time:   b.Time.Unix(),
			Output: h.Update(b),
		}
	}
	return out
}
