# Solana LOB Matching Engine

A low-latency, containerized **Limit Order Book (LOB) matching engine** built for high-throughput order flow — benchmarked against simulated SOL/USD price action. The core matching logic is written in Go for deterministic, sub-microsecond execution, with Redis as the in-process message bus between a Python gateway and the engine.

Designed as an infrastructure reference for teams building on-chain execution layers, co-location systems, or off-chain clearing services for Solana-based markets.

---

## Architecture

```
[Gateway / Order Source]
        │  RPUSH engine:orders_in
        ▼
    [ Redis ]
        │  BLPOP engine:orders_in
        ▼
[Go Matching Engine]  ──PUBLISH engine:trades_out──▶  [ Trade Consumer / Risk Layer ]
```

| Component         | Language   | Role                                                              |
|-------------------|------------|-------------------------------------------------------------------|
| `engine/`         | Go 1.20    | Price-time priority LOB, binary search insertion, trade emission  |
| `gateway/`        | Python 3.10| Order injection, stress testing, trade feed subscription          |
| Redis 7           | —          | Zero-copy message bus: `engine:orders_in` (list), `engine:trades_out` (pub/sub) |

**Matching model:** Price-time priority. Bids sorted descending (best bid first), asks sorted ascending (best ask first). Taker orders walk the book and execute partial fills until exhausted or no match. Residual resting size is inserted via binary search — `O(log n)` insert, `O(1)` pop on full fill.

Trade executions are published as nanosecond-timestamped JSON to `engine:trades_out`.

---

## Prerequisites

- [Docker](https://docs.docker.com/get-docker/) + [Docker Compose](https://docs.docker.com/compose/)
- No local Go or Python installation required — everything runs containerized.

---

## Running the Engine

### 1. Build and start all services

```bash
docker compose up --build
```

This brings up three services: `redis`, `matching-engine`, and `gateway`. The Go engine starts consuming orders immediately on `engine:orders_in`.

---

### 2. Run the stress test (100k orders, 10 threads)

In a separate terminal, exec into the gateway container and fire the load generator:

```bash
docker compose exec gateway python stress_test.py
```

This spawns 10 threads, each pushing 10,000 randomized limit orders (price range: $145–$155, simulating SOL spot) via pipelined Redis writes. Redis pipeline batching is flushed every 1,000 orders per thread to minimize round-trip overhead.

Expected output:
```
🚀 Starting Stress Test: 100000 orders across 10 threads...
✅ Thread 3 finished pushing 10000 orders.
...
🏁 Finished pushing payload in X.XX seconds.
```

---

### 3. Monitor live trade executions

In another terminal, subscribe to the outbound trade feed:

```bash
docker compose exec gateway python listen_trades.py
```

This subscribes to the `engine:trades_out` pub/sub channel and prints a running count of executed trades in real time:

```
🎧 Listening for executed trades from the Go engine...
Executed Trades: 47382
```

---

## Graceful Shutdown

Stop all services and clean up containers:

```bash
docker compose down
```

To also remove volumes (clears Redis state):

```bash
docker compose down -v
```

The Go engine handles `BLPOP` with a blocking timeout of `0` (indefinite wait), so it exits cleanly when Docker sends `SIGTERM` — no order corruption on shutdown.

---

## Order Schema

Orders are JSON-serialized and pushed onto the `engine:orders_in` Redis list:

```json
{
  "id":        "ord_0_4291",
  "side":      "buy",
  "price":     149.73,
  "size":      42,
  "timestamp": 1715123456.789
}
```

Executed trades are published to `engine:trades_out`:

```json
{
  "maker_order_id": "ord_2_1100",
  "taker_order_id": "ord_7_3821",
  "price":          150.25,
  "size":           17,
  "timestamp":      1715123456912345678
}
```

`timestamp` on trades is `UnixNano` (int64) for tick-level audit trail compatibility.

---

## Resource Limits

The matching engine container is CPU-pinned and memory-bounded via Docker Compose:

```yaml
deploy:
  resources:
    limits:
      cpus: '2.0'
      memory: 2G
```

Adjust these in `docker-compose.yml` to reflect your target deployment topology (co-lo, bare metal, Kubernetes resource requests).

---

## Possible Extensions

This engine is a clean, minimal foundation. Below are the natural production and research extensions:

### Execution & Protocol
- **Order types:** Add IOC (Immediate-or-Cancel), FOK (Fill-or-Kill), and stop-limit orders — requires per-order flags and a post-match sweep pass.
- **Market orders:** Bypass price check, walk the full opposite side until size is exhausted or book is empty.
- **Cancel / modify:** Expose a `engine:orders_cancel` channel; maintain an O(1) order ID → book position index map for instant removal.

### On-Chain Integration
- **Solana settlement layer:** Route executed trades from `engine:trades_out` to a Solana program (via `@solana/web3.js` or the Rust SDK) to settle fills on-chain — engine acts as the off-chain clearing house, chain is the final settlement layer.
- **OpenBook / Phoenix compatibility:** Align order schema with OpenBook v2 or Phoenix DEX instruction layout so the engine can serve as a local simulation / shadow book for live on-chain markets.

### Market Data
- **Level 2 snapshots:** Emit periodic bid/ask depth snapshots (top N levels) to a `engine:l2_snapshot` channel for downstream risk, quoting, or charting.
- **VWAP / TWAP feeds:** Aggregate trade stream into rolling execution analytics.

### Infrastructure
- **Persistence:** Checkpoint the order book state to Redis Streams or a flat file on graceful shutdown; replay on startup for crash recovery.
- **Multi-instrument:** Shard by symbol — one Go goroutine + book per instrument, keyed as `engine:orders_in:{SYMBOL}`.
- **Prometheus metrics:** Instrument order processing latency, book depth, and match rate via `prometheus/client_golang`.
- **Kubernetes deployment:** Promote `docker-compose.yml` to Helm chart; run the engine as a latency-sensitive pod with CPU isolation (`cpuManager` policy `static`).

### Research & Simulation
- **Adversarial order flow:** Inject layering, spoofing, and momentum-ignition patterns via the stress test to benchmark surveillance detection logic.
- **Market microstructure modeling:** Replace the uniform random price distribution with a mean-reverting Ornstein-Uhlenbeck process to simulate realistic SOL tick dynamics.
- **Fee modeling:** Add taker/maker fee tiers and track PnL per participant ID for exchange simulation.

---

## Project Structure

```
.
├── docker-compose.yml
├── engine/
│   ├── Dockerfile
│   ├── go.mod
│   └── main.go          # LOB data structures, matching logic, Redis I/O
└── gateway/
    ├── Dockerfile
    ├── requirements.txt
    ├── main.py
    ├── stress_test.py    # 100k-order load generator (10 threads, pipelined)
    └── listen_trades.py  # pub/sub trade feed consumer
```

---

## License

MIT
