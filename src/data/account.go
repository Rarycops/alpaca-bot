package data

import (
	"fmt"

	"github.com/alpacahq/alpaca-trade-api-go/alpaca"
)

var currentURL string

func Init(env string) {
	switch env {
	case "live":
		currentURL = "https://api.alpaca.markets"
	case "paper":
		currentURL = "https://paper-api.alpaca.markets"
	default:
		fmt.Printf("Unknown environment '%s', defaulting to paper.\n", env)
		currentURL = "https://paper-api.alpaca.markets"
	}

	alpaca.SetBaseUrl(currentURL)
}

func BaseURL() string {
	return currentURL
}
