package data

import (
	"context"
	"log"
	"time"

	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata"
	"github.com/alpacahq/alpaca-trade-api-go/v3/marketdata/stream"
)

type Bar struct {
	Type   string    // T
	Symbol string    // S
	Open   float64   // o
	High   float64   // h
	Low    float64   // l
	Close  float64   // c
	Volume float64   // v
	VWAP   float64   // vw
	Trades int       // n
	Time   time.Time // t
}

type alpacaLogger struct{}

func (l *alpacaLogger) Infof(f string, v ...interface{})  { log.Printf("INFO: "+f, v...) }
func (l *alpacaLogger) Warnf(f string, v ...interface{})  { log.Printf("WARN: "+f, v...) }
func (l *alpacaLogger) Errorf(f string, v ...interface{}) { log.Printf("ERROR: "+f, v...) }

type CryptoStream struct {
	apiKey string
	secret string
	feed   string
	Bars   chan Bar
}

func New(apiKey, apiSecret, feed string) *CryptoStream {
	return &CryptoStream{
		apiKey: apiKey,
		secret: apiSecret,
		feed:   feed,
		Bars:   make(chan Bar),
	}
}

func (s *CryptoStream) Start(ctx context.Context, symbols []string) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
			if err := s.connectAndListen(ctx, symbols); err != nil {
				log.Printf("stream error: %v — retry in 5s", err)
				time.Sleep(5 * time.Second)
			}
		}
	}
}

func (s *CryptoStream) connectAndListen(ctx context.Context, symbols []string) error {
	push := func(b stream.CryptoBar, kind string) {
		s.Bars <- Bar{
			Type:   kind,
			Symbol: b.Symbol,
			Time:   b.Timestamp,
			Open:   b.Open,
			High:   b.High,
			Low:    b.Low,
			Close:  b.Close,
			Volume: b.Volume,
			VWAP:   b.VWAP,
		}
	}

	client := stream.NewCryptoClient(
		marketdata.CryptoFeed(s.feed),
		stream.WithCredentials(s.apiKey, s.secret),
		stream.WithLogger(&alpacaLogger{}),
		stream.WithCryptoBars(func(b stream.CryptoBar) {
			push(b, "bar")
		}, symbols...),
		stream.WithCryptoUpdatedBars(func(b stream.CryptoBar) {
			push(b, "updated")
		}, symbols...),
	)

	if err := client.Connect(ctx); err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return nil
	case err := <-client.Terminated():
		return err
	}
}
