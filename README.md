tests: go run src/backtest/backtest.go -symbols BTC/USD -start  2025-01-01 -end    2026-03-31 -tf     1Hour -loc    us

Prompt: Algorithmic Strategy Specification (Heikin-Ashi Swing)

Objective: Act as an expert quantitative developer. Translate the following
discretionary swing trading strategy into a precise algorithmic trading logic.
This strategy uses Heikin-Ashi (HA) candles to capture trends on Gold (XAUUSD)
by filtering noise and using multi-timeframe confirmation.

1. Data Requirements & Calculations

- Asset: Highly trending pairs (e.g., XAUUSD, US30).
- Timeframes: Daily (HTF) for trend bias; 1-Hour (LTF) for execution.
- Heikin-Ashi Formulas: The algorithm must calculate HA values from standard
    OHLC data:
  - HA\_Close = (Open + High + Low + Close) / 4
  - HA\_Open = (prev\_HA\_Open + prev\_HA\_Close) / 2
  - HA\_High = Max(High, HA\_Open, HA\_Close)
  - HA\_Low = Min(Low, HA\_Open, HA\_Close)

1. Strategy Parameters (User Inputs)

- Momentum Threshold: Factor of average body size (Default: 1.5x).
- S/R Lookback: Period for identifying peaks/valleys (Default: 50).
- Risk Management: Fixed % or ATR-based stop loss.

1. Entry Logic Flow

Step A: Determine HTF Bias (Daily Chart)

- Bullish Bias: Daily HA\_Close > HA\_Open AND HA\_Low = HA\_Open (Flat
    bottom).
- Bearish Bias: Daily HA\_Close < HA\_Open AND HA\_High = HA\_Open (Flat top).

Step B: S/R Zone Filter

- Identify the highest HA\_High (Resistance) and lowest HA\_Low (Support) of
    the last 50 days.
- Long Filter: Price must be above or breaking out of the 50-day Resistance.
- Short Filter: Price must be below or breaking down from the 50-day Support.

Step C: Execution Trigger (1-Hour Chart)

- Long Entry: HTF Bias is Bullish + 1H HA\_Low = HA\_Open (Flat bottom) + 1H
    HA\_Close > HA\_Open (Green) + Body Size > (SMA of Body Size * Momentum
    Threshold).
- Short Entry: HTF Bias is Bearish + 1H HA\_High = HA\_Open (Flat top) + 1H
    HA\_Close < HA\_Open (Red) + Body Size > (SMA of Body Size * Momentum
    Threshold).

1. Exit Logic (The "No-Emotion" Rule)

- Primary Exit: Close position immediately upon the close of the first 1-Hour
    HA candle of the opposite color.
  - If Long, exit on Red HA Close.
  - If Short, exit on Green HA Close.
- Trailing Stop: (Optional) Implement a trailing stop that moves to the
    HA\_Open of the previous 3 candles to lock in profit during massive moves.

1. Strategy Constraints

- Consolidation Filter: Do not trade if the last 3 HA candles have wicks on
    both sides (indecision).
- Weekend Rule: Close all positions before the Friday market close to avoid
    gap risk.

Task: Please generate the [Insert Language: e.g., Pine Script v5 / Python /
MQL5] code for this strategy, including backtesting capabilities and visual
alerts for the "No-Wick" entry candles.
