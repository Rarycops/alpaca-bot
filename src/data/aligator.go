package data

import (
	"sync"
)

// AlligatorValues holds the three smoothed moving average lines for one bar.
// Zero values indicate the indicator is still in its warm-up phase.
type AlligatorValues struct {
	Jaw   float64 // "Mandíbula" – SMMA(13), shifted 8 bars forward (blue)
	Teeth float64 // "Dientes"   – SMMA(8),  shifted 5 bars forward (red)
	Lips  float64 // "Labios"    – SMMA(5),  shifted 3 bars forward (green)
}

// AlligatorSignal is a simple trend signal derived from line order.
type AlligatorSignal int

const (
	AlligatorNeutral AlligatorSignal = iota // lines intertwined – "sleeping"
	AlligatorBullish                        // Lips > Teeth > Jaw – trending up
	AlligatorBearish                        // Lips < Teeth < Jaw – trending down
)

func (s AlligatorSignal) String() string {
	switch s {
	case AlligatorBullish:
		return "bullish"
	case AlligatorBearish:
		return "bearish"
	default:
		return "neutral"
	}
}

// smmaState holds incremental state for a single Smoothed Moving Average.
type smmaState struct {
	period int
	count  int
	value  float64 // current SMMA; 0 during warm-up
}

// update ingests the next source value and returns the new SMMA (0 during warm-up).
// Wilder's SMMA formula:
//
//	first value  = simple average of first `period` samples
//	subsequent   = (prev * (n-1) + new) / n
func (s *smmaState) update(src float64) float64 {
	s.count++
	n := float64(s.period)

	switch {
	case s.count < s.period:
		// Accumulate running mean toward the seed value.
		s.value += (src - s.value) / float64(s.count)
		return 0
	case s.count == s.period:
		// Finalise the seed as a plain average over exactly `period` bars.
		s.value += (src - s.value) / float64(s.count)
		return s.value
	default:
		// Wilder smoothing.
		s.value = (s.value*(n-1) + src) / n
		return s.value
	}
}

// symbolAlligatorState holds per-symbol SMMA states and the shift buffers.
type symbolAlligatorState struct {
	jaw   smmaState
	teeth smmaState
	lips  smmaState

	// Ring-buffer queues implement the forward-shift (displacement).
	// A value of 0 in the queue means "not yet available".
	jawBuf   []float64
	teethBuf []float64
	lipsBuf  []float64

	jawIdx   int
	teethIdx int
	lipsIdx  int
}

func newSymbolState(jawShift, teethShift, lipsShift int) *symbolAlligatorState {
	return &symbolAlligatorState{
		jaw:      smmaState{period: 13},
		teeth:    smmaState{period: 8},
		lips:     smmaState{period: 5},
		jawBuf:   make([]float64, jawShift),
		teethBuf: make([]float64, teethShift),
		lipsBuf:  make([]float64, lipsShift),
	}
}

// enqueue pushes a new SMMA value into a shift buffer and returns the value
// that has been displaced (i.e. the value `shift` bars ago).
func enqueue(buf []float64, idx *int, val float64) float64 {
	if len(buf) == 0 {
		return val
	}
	out := buf[*idx]
	buf[*idx] = val
	*idx = (*idx + 1) % len(buf)
	return out
}

// Alligator computes Williams' Alligator indicator per symbol.
//
// Default parameters (matching TradingView / Bill Williams):
//
//	Jaw   : SMMA(13) shifted 8 bars
//	Teeth : SMMA(8)  shifted 5 bars
//	Lips  : SMMA(5)  shifted 3 bars
//
// The source price is the bar's median price: (High + Low) / 2.
// Returns zero AlligatorValues until the respective warm-up period is complete.
type Alligator struct {
	mu         sync.Mutex
	jawShift   int
	teethShift int
	lipsShift  int
	states     map[string]*symbolAlligatorState
}

// NewAlligator creates an Alligator with the classic Bill Williams parameters.
// Pass 0 for any argument to use the default value.
func NewAlligator(jawShift, teethShift, lipsShift int) *Alligator {
	if jawShift <= 0 {
		jawShift = 8
	}
	if teethShift <= 0 {
		teethShift = 5
	}
	if lipsShift <= 0 {
		lipsShift = 3
	}
	return &Alligator{
		jawShift:   jawShift,
		teethShift: teethShift,
		lipsShift:  lipsShift,
		states:     make(map[string]*symbolAlligatorState),
	}
}

// Compute ingests a raw Bar and returns the current AlligatorValues.
// The source used is the median price (High+Low)/2, as per Bill Williams.
// Lines are 0 until their warm-up + shift period is satisfied.
func (al *Alligator) Compute(b Bar) AlligatorValues {
	al.mu.Lock()
	defer al.mu.Unlock()

	st, ok := al.states[b.Symbol]
	if !ok {
		st = newSymbolState(al.jawShift, al.teethShift, al.lipsShift)
		al.states[b.Symbol] = st
	}

	src := (b.High + b.Low) / 2.0 // median price

	jawRaw := st.jaw.update(src)
	teethRaw := st.teeth.update(src)
	lipsRaw := st.lips.update(src)

	// Push through shift buffers; the displaced value is what we publish.
	jawOut := enqueue(st.jawBuf, &st.jawIdx, jawRaw)
	teethOut := enqueue(st.teethBuf, &st.teethIdx, teethRaw)
	lipsOut := enqueue(st.lipsBuf, &st.lipsIdx, lipsRaw)

	return AlligatorValues{
		Jaw:   jawOut,
		Teeth: teethOut,
		Lips:  lipsOut,
	}
}

// Signal derives a trend signal from an AlligatorValues snapshot.
// Returns AlligatorNeutral when any line is still warming up (value == 0).
func (v AlligatorValues) Signal() AlligatorSignal {
	if v.Jaw == 0 || v.Teeth == 0 || v.Lips == 0 {
		return AlligatorNeutral
	}
	switch {
	case v.Lips > v.Teeth && v.Teeth > v.Jaw:
		return AlligatorBullish
	case v.Lips < v.Teeth && v.Teeth < v.Jaw:
		return AlligatorBearish
	default:
		return AlligatorNeutral
	}
}

// Value returns the last computed AlligatorValues for a symbol without
// recalculating (useful for read-only access from other goroutines).
func (al *Alligator) Value(sym string) AlligatorValues {
	al.mu.Lock()
	defer al.mu.Unlock()

	st, ok := al.states[sym]
	if !ok {
		return AlligatorValues{}
	}
	// Peek at the head of each shift buffer (the most-recently published value).
	peek := func(buf []float64, idx int) float64 {
		if len(buf) == 0 {
			return 0
		}
		// The last written slot is at (idx - 1 + len) % len.
		return buf[(idx-1+len(buf))%len(buf)]
	}
	return AlligatorValues{
		Jaw:   peek(st.jawBuf, st.jawIdx),
		Teeth: peek(st.teethBuf, st.teethIdx),
		Lips:  peek(st.lipsBuf, st.lipsIdx),
	}
}
