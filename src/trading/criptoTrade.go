package trade

import (
	"fmt"
	"log"
	"strings"

	"github.com/alpacahq/alpaca-trade-api-go/v3/alpaca"
	"github.com/shopspring/decimal"
)

// Trader wraps the Alpaca client and exposes Buy/Sell for crypto pairs.
type Trader struct {
	client *alpaca.Client
}

// NewTrader creates a Trader.
// Credentials are read from env vars if opts fields are empty.
// For paper trading pass BaseURL: "https://paper-api.alpaca.markets"
func NewTrader(opts *alpaca.ClientOpts) *Trader {
	var client *alpaca.Client
	if opts != nil {
		client = alpaca.NewClient(*opts)
	} else {
		client = alpaca.NewClient(alpaca.ClientOpts{})
	}
	return &Trader{client: client}
}

// OrderResult holds the essentials of a placed order.
type OrderResult struct {
	ID     string
	Symbol string
	Side   alpaca.Side
	Qty    decimal.Decimal
	Type   alpaca.OrderType
	Status string
}

// BuyMarket places a market buy for an exact base-asset qty (e.g. 0.001 BTC).
func (t *Trader) BuyMarket(symbol string, qty float64) (*OrderResult, error) {
	return t.placeQtyOrder(symbol, qty, alpaca.Buy, alpaca.Market)
}

// BuyNotional places a market buy for a USD notional amount (e.g. $500).
// Alpaca calculates the qty automatically.
func (t *Trader) BuyNotional(symbol string, notionalUSD float64) (*OrderResult, error) {
	n := decimal.NewFromFloat(notionalUSD).Round(2)
	req := alpaca.PlaceOrderRequest{
		Symbol:      symbol,
		Notional:    &n,
		Side:        alpaca.Buy,
		Type:        alpaca.Market,
		TimeInForce: alpaca.GTC,
	}
	return t.submit(req)
}

// SellMarket places a market sell for an exact base-asset qty (e.g. 0.001 BTC).
func (t *Trader) SellMarket(symbol string, qty float64) (*OrderResult, error) {
	return t.placeQtyOrder(symbol, qty, alpaca.Sell, alpaca.Market)
}

// BuyLimit places a limit buy order.
func (t *Trader) BuyLimit(symbol string, qty, limitPrice float64) (*OrderResult, error) {
	return t.placeLimitOrder(symbol, qty, limitPrice, alpaca.Buy)
}

// SellLimit places a limit sell order.
func (t *Trader) SellLimit(symbol string, qty, limitPrice float64) (*OrderResult, error) {
	return t.placeLimitOrder(symbol, qty, limitPrice, alpaca.Sell)
}

// CancelOrder cancels an open order by its Alpaca order ID.
func (t *Trader) CancelOrder(orderID string) error {
	if err := t.client.CancelOrder(orderID); err != nil {
		return fmt.Errorf("cancel order %s: %w", orderID, err)
	}
	log.Printf("[TRADE] cancelled order %s", orderID)
	return nil
}

// GetOpenOrders returns all open orders, optionally filtered by symbol.
// Pass "" to get all open orders.
func (t *Trader) GetOpenOrders(symbol string) ([]alpaca.Order, error) {
	req := alpaca.GetOrdersRequest{Status: "open"}
	if symbol != "" {
		req.Symbols = []string{positionSymbol(symbol)}
	}
	orders, err := t.client.GetOrders(req)
	if err != nil {
		return nil, fmt.Errorf("get open orders: %w", err)
	}
	return orders, nil
}

// GetPosition returns the current position for a symbol.
func (t *Trader) GetPosition(symbol string) (*alpaca.Position, error) {
	pos, err := t.client.GetPosition(positionSymbol(symbol))
	if err != nil {
		return nil, fmt.Errorf("get position %s: %w", symbol, err)
	}
	return pos, nil
}

// GetAccount returns current account info (buying power, equity, etc.).
func (t *Trader) GetAccount() (*alpaca.Account, error) {
	acct, err := t.client.GetAccount()
	if err != nil {
		return nil, fmt.Errorf("get account: %w", err)
	}
	return acct, nil
}

// ──────────────────────────────────────────
// internal helpers
// ──────────────────────────────────────────

func (t *Trader) placeQtyOrder(symbol string, qty float64, side alpaca.Side, orderType alpaca.OrderType) (*OrderResult, error) {
	q := decimal.NewFromFloat(qty)
	req := alpaca.PlaceOrderRequest{
		Symbol:      symbol,
		Qty:         &q,
		Side:        side,
		Type:        orderType,
		TimeInForce: alpaca.GTC,
	}
	return t.submit(req)
}

func (t *Trader) placeLimitOrder(symbol string, qty, limitPrice float64, side alpaca.Side) (*OrderResult, error) {
	q := decimal.NewFromFloat(qty)
	lp := decimal.NewFromFloat(limitPrice)
	req := alpaca.PlaceOrderRequest{
		Symbol:      symbol,
		Qty:         &q,
		Side:        side,
		Type:        alpaca.Limit,
		LimitPrice:  &lp,
		TimeInForce: alpaca.GTC,
	}
	return t.submit(req)
}

func (t *Trader) submit(req alpaca.PlaceOrderRequest) (*OrderResult, error) {
	order, err := t.client.PlaceOrder(req)
	if err != nil {
		return nil, fmt.Errorf("place order %s %s: %w", req.Side, req.Symbol, err)
	}

	result := &OrderResult{
		ID:     order.ID,
		Symbol: order.Symbol,
		Side:   order.Side,
		Type:   order.Type,
		Status: order.Status,
	}
	if order.Qty != nil {
		result.Qty = *order.Qty
	}

	log.Printf("[TRADE] %s %s qty=%s type=%s id=%s status=%s",
		result.Side, result.Symbol, result.Qty.StringFixed(2), result.Type, result.ID, result.Status)

	return result, nil
}

// GetOrder returns a single order by ID with its current status.
func (t *Trader) GetOrder(orderID string) (*alpaca.Order, error) {
	order, err := t.client.GetOrder(orderID)
	if err != nil {
		return nil, fmt.Errorf("get order %s: %w", orderID, err)
	}
	return order, nil
}

func positionSymbol(symbol string) string {
	return strings.ReplaceAll(symbol, "/", "")
}
