# Benchmarks

How to run:

```
go test -run '^$' -bench . -benchmem -count=3 ./internal/engine/
```

## Run 1 – sorted-slice order book (Phase 1 baseline)

- Date: 2026-12-25
- Machine: 12th Gen Intel Core i5-1235U, Windows 11, Go 1.24.6
- Book design: each side is a slice of price levels sorted best-first; each level is a FIFO slice of orders; `map[orderID]*Order` for cancel lookup.

| Benchmark | What it measures | ns/op (3 runs) | Orders/sec | Allocs/op |
|---|---|---|---|---|
| `BookPlaceRandom` | random limit/market mix on one book, no goroutines | 272.0 / 284.0 / 272.9 | ~3.5–3.7 million | 2 |
| `BookMatch` | rest one sell + one buy that fully matches it | 273.3 / 318.1 / 263.3 | – | 5 |
| `EngineThroughput` | full path: `Place` → channel → symbol goroutine → book → event | 685.0 / 708.8 / 667.2 | ~1.4–1.5 million | 6 |

Notes:
- Going through the channel and goroutine costs about 2.5× more than calling the book directly. That's the price of the "one goroutine owns the book" design, and it buys us safety without any mutex.
- These numbers cover a single symbol. Each symbol runs in its own goroutine, so different symbols are processed in parallel.
- p99 match latency will be measured in Phase 5 with a Prometheus histogram.
