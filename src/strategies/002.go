// Strategy 002 Logic: "The Agnostic Logic Filter"
// This code uses a Technical Trigger (Alligator + Heikin Ashi) as the first gate and a Reasoning Agent as the second gate.
// Required Env Vars:
// LLM_PROVIDER: openai or local (or anthropic if you extend it)
// LLM_API_KEY: Your key (use sk-xxxx for OpenAI or ollama for local)
// LLM_BASE_URL: The endpoint (e.g., http://localhost:11434/v1 for Ollama or https://api.openai.com/v1)
// LLM_MODEL: The model name (e.g., llama3, gpt-4o, mistral)

package strategy

import (
	"alpaca-bot/src/data"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// LLMResponse is the expected JSON format from any LLM provider
type LLMResponse struct {
	Decision string  `json:"decision"` // BUY, SELL, or HOLD
	Reason   string  `json:"reason"`
	Conf     float64 `json:"confidence"`
}

// S002 Strategy Struct
type S002 struct {
	mu         sync.RWMutex
	base       BaseStrategy
	alligator  *data.Alligator
	history    map[string][]data.BarPair
	pending    map[string]bool
	maxHistory int

	// Agnostic Config
	providerUrl string
	apiKey      string
	modelName   string
	client      *http.Client
}

func NewS002(alligator *data.Alligator) *S002 {
	return &S002{
		base:        NewBaseStrategy(),
		alligator:   alligator,
		history:     make(map[string][]data.BarPair),
		pending:     make(map[string]bool),
		maxHistory:  15,
		providerUrl: os.Getenv("LLM_BASE_URL"), // e.g. http://localhost:11434/v1
		apiKey:      os.Getenv("LLM_API_KEY"),
		modelName:   os.Getenv("LLM_MODEL"),
		client:      &http.Client{Timeout: 30 * time.Second},
	}
}

func (s *S002) InPosition(symbol string) bool {
	return s.base.InPosition(symbol)
}

func (s *S002) Evaluate(pair data.BarPair) Signal {
	s.mu.Lock()
	symbol := pair.HA.Symbol

	// 1. Maintain History for LLM context (always, regardless of position)
	s.history[symbol] = append(s.history[symbol], pair)
	if len(s.history[symbol]) > s.maxHistory {
		s.history[symbol] = s.history[symbol][1:]
	}

	// 2. EXIT PATH — already in position: evaluate exit conditions directly,
	// no LLM needed. This is fast, deterministic, and avoids unnecessary cost.
	if s.base.inPosition[symbol] {
		av := s.alligator.Compute(pair.Raw)
		if exitCondition(pair.HA) || av.Signal() == data.AlligatorBearish {
			s.base.SetPosition(symbol, false)
			s.mu.Unlock()
			return SignalSell
		}
		s.mu.Unlock()
		return SignalNone
	}

	// 3. ENTRY PATH — not in position: apply technical gate first.
	av := s.alligator.Compute(pair.Raw)

	// Technical Gate: Bullish Alligator + HA strength
	isTechBuy := av.Signal() == data.AlligatorBullish && pair.HA.Bullish && pair.HA.NoLower
	// Technical Gate: Bearish Alligator + HA strength
	isTechSell := av.Signal() == data.AlligatorBearish && !pair.HA.Bullish && pair.HA.NoUpper

	// Not a technical signal, or LLM call already in-flight for this symbol
	if (!isTechBuy && !isTechSell) || s.pending[symbol] {
		s.mu.Unlock()
		return SignalNone
	}

	// Not enough history yet for meaningful LLM context
	if len(s.history[symbol]) < s.maxHistory {
		s.mu.Unlock()
		return SignalNone
	}

	s.pending[symbol] = true
	s.mu.Unlock() // Unlock before LLM call so other symbols aren't blocked

	// Trigger LLM Veto — only fires on entries
	sig := s.callLLM(symbol, isTechBuy)

	// If LLM approved a buy, record the position
	if sig == SignalBuy {
		s.mu.Lock()
		s.base.SetPosition(symbol, true)
		s.mu.Unlock()
	}

	return sig
}

func (s *S002) callLLM(symbol string, isBuyTrigger bool) Signal {
	defer func() {
		s.mu.Lock()
		s.pending[symbol] = false
		s.mu.Unlock()
	}()

	// 1. Build the prompt
	s.mu.RLock()
	history := make([]data.BarPair, len(s.history[symbol]))
	copy(history, s.history[symbol])
	s.mu.RUnlock()

	var contextStr string
	for _, h := range history {
		contextStr += fmt.Sprintf("Time:%s Price:%.2f HA_Bullish:%v Vol:%.2f\n",
			h.Raw.Time.Format("15:04"), h.Raw.Close, h.HA.Bullish, h.Raw.Volume)
	}

	direction := "BUY/LONG"
	if !isBuyTrigger {
		direction = "SELL/SHORT"
	}

	prompt := fmt.Sprintf(`Analyze %s. Our indicators suggest a %s.
Recent History:
%s
Does the price action suggest a high-probability continuation or a reversal? 
Return JSON format only: {"decision": "BUY|SELL|HOLD", "reason": "...", "confidence": 0.0-1.0}`,
		symbol, direction, contextStr)

	// 2. Prepare request
	requestBody := map[string]interface{}{
		"model": s.modelName,
		"messages": []map[string]string{
			{"role": "system", "content": "You are a professional quantitative risk manager. You ONLY respond in valid JSON. No preamble, no explanation outside the JSON."},
			{"role": "user", "content": prompt},
		},
		"temperature": 0.1,
	}

	// 3. Post to LLM
	respRaw, err := s.postToLLM(requestBody)
	if err != nil {
		log.Printf("[LLM ERROR] %s: %v", symbol, err)
		return SignalNone
	}

	// --- CLEANING LOGIC START ---
	first := strings.Index(respRaw, "{")
	last := strings.LastIndex(respRaw, "}")

	if first == -1 || last == -1 {
		log.Printf("[LLM PARSE ERROR] %s: No JSON object found in response. Raw: %s", symbol, respRaw)
		return SignalNone
	}
	cleanJSON := respRaw[first : last+1]
	// --- CLEANING LOGIC END ---

	// 4. Parse the cleaned JSON
	var decision LLMResponse
	if err := json.Unmarshal([]byte(cleanJSON), &decision); err != nil {
		log.Printf("[LLM PARSE ERROR] %s: %v | Cleaned: %s", symbol, err, cleanJSON)
		return SignalNone
	}

	// 5. Signal Logic
	log.Printf("\033[35m[LLM AGENT]\033[0m %s -> %s (Conf: %.2f) Reason: %s",
		symbol, decision.Decision, decision.Conf, decision.Reason)

	if decision.Conf < 0.70 {
		log.Printf("[STRATEGY] %s: LLM confidence too low (%.2f)", symbol, decision.Conf)
		return SignalNone
	}

	if decision.Decision == "BUY" && isBuyTrigger {
		return SignalBuy
	}
	if decision.Decision == "SELL" && !isBuyTrigger {
		return SignalSell
	}

	return SignalNone
}

func (s *S002) postToLLM(payload interface{}) (string, error) {
	data, _ := json.Marshal(payload)

	// The endpoint is usually /chat/completions in OpenAI-compatible APIs
	url := fmt.Sprintf("%s/chat/completions", s.providerUrl)

	req, err := http.NewRequest("POST", url, bytes.NewBuffer(data))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	// Extract the content from the OpenAI response structure
	var result struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("failed to decode provider response: %s", string(body))
	}

	if len(result.Choices) == 0 {
		return "", fmt.Errorf("empty response from LLM")
	}

	return result.Choices[0].Message.Content, nil
}
