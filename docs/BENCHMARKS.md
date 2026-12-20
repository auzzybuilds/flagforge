# Benchmarks

All measurements below were taken on 2026-12-18 on a Linux x86_64 cloud VM:

- CPU: `AMD Ryzen 7 3800X 8-Core Processor`, 2 vCPU visible to the VM
- OS: Linux x86_64 (Ubuntu 24.04 container)
- Go: go1.23.6 linux/amd64
- Network: loopback (`127.0.0.1`)
- FlagForge: this commit, built with `go build`

The machine is a shared VM, so absolute numbers are indicative. Re-run the commands below to measure your own environment.

## 1. Evaluation micro-benchmarks

Command:

```bash
go test -run '^$' -bench . -benchmem -count=3 ./internal/eval
```

Raw output:

```text
goos: linux
goarch: amd64
pkg: github.com/verkstaddev/flagforge/internal/eval
cpu: AMD Ryzen 7 3800X 8-Core Processor
BenchmarkEvaluate-2           38683549              35.32 ns/op            0 B/op          0 allocs/op
BenchmarkEvaluate-2           38154676              33.47 ns/op            0 B/op          0 allocs/op
BenchmarkEvaluate-2           39507670              33.82 ns/op            0 B/op          0 allocs/op
BenchmarkEvaluateParallel-2   21716757              46.95 ns/op            2 B/op          0 allocs/op
BenchmarkEvaluateParallel-2   25504143              51.43 ns/op            2 B/op          0 allocs/op
BenchmarkEvaluateParallel-2   26325794              48.84 ns/op            2 B/op          0 allocs/op
BenchmarkBucket-2             51378200              25.28 ns/op            0 B/op          0 allocs/op
BenchmarkBucket-2             45659184              26.09 ns/op            0 B/op          0 allocs/op
BenchmarkBucket-2             52147251              29.02 ns/op            0 B/op          0 allocs/op
PASS
ok      github.com/verkstaddev/flagforge/internal/eval   11.942s
```

Interpretation:

- `BenchmarkEvaluate` evaluates an enabled 50% flag with allow and deny lists for a fixed user: ~33–35 ns/op, zero allocations.
- `BenchmarkEvaluateParallel` spreads work across goroutines (`GOMAXPROCS=2`): ~47–51 ns/op with 2 B/op from the benchmark's own user-key loop.
- `BenchmarkBucket` hashes only: ~25–29 ns/op, zero allocations.

## 2. HTTP evaluation load test

Setup:

```bash
# Fresh demo data
go run ./cmd/flagforge serve --addr 127.0.0.1:8099 --data /tmp/flagforge-bench.json &
BASE=http://127.0.0.1:8099 ./scripts/demo.sh
# Copy the printed SDK key, then:
go run ./cmd/flagbench -url http://127.0.0.1:8099 -flag checkout-redesign \
  -api-key "$SDK_KEY" -workers 20 -duration 3s
```

Raw output:

```text
flagforge evaluate load test
target: http://127.0.0.1:8099  flag: checkout-redesign  workers: 20  duration: 3.00s
requests: 45972  ok: 45972  errors: 0  throughput: 15321.0 req/s
latency ms  p50: 1.041  p95: 3.296  p99: 5.100  max: 11.240
```

Notes:

- Each request sends `POST /api/evaluate` with a fresh `userKey`, JSON body and `Authorization: Bearer <SDK key>`.
- The response includes flag lookup, user override checks, bucket computation, JSON encoding and all middleware (request ID, JSON logging, security headers, metrics).
- The request log writes one JSON line per request to stdout; in the run above stdout was redirected to a file.
- Latency is measured client-side and includes connection reuse over loopback. The load generator uses keep-alive connections and 20 concurrent workers.

## What is not measured

- No TLS termination was in the path (plain HTTP on loopback).
- The dashboard UI was not load-tested; only `/api/evaluate`.
- No persistence writes happen during evaluation, so the JSON snapshot write path is not part of these numbers. Flag mutations are O(file size) rewrites and are intended for low-frequency admin actions.
