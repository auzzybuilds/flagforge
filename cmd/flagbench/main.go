// Command flagbench is a small HTTP load generator for POST /api/evaluate.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p/100.0*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func main() {
	baseURL := flag.String("url", "http://127.0.0.1:8099", "FlagForge base URL")
	flagKey := flag.String("flag", "demo-checkout", "flag key to evaluate")
	apiKey := flag.String("api-key", os.Getenv("FLAGBENCH_KEY"), "SDK key (or set FLAGBENCH_KEY)")
	workers := flag.Int("workers", 20, "concurrent workers")
	duration := flag.Duration("duration", 3*time.Second, "test duration")
	userPrefix := flag.String("user-prefix", "bench-user", "prefix for generated user keys")
	flag.Parse()

	if strings.TrimSpace(*apiKey) == "" {
		fmt.Fprintln(os.Stderr, "flagbench: -api-key or FLAGBENCH_KEY is required")
		os.Exit(2)
	}
	if *workers < 1 {
		fmt.Fprintln(os.Stderr, "flagbench: -workers must be at least 1")
		os.Exit(2)
	}
	*baseURL = strings.TrimRight(*baseURL, "/")

	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        *workers * 2,
			MaxIdleConnsPerHost: *workers * 2,
			IdleConnTimeout:     60 * time.Second,
		},
	}

	// Preflight so connection errors do not count as evaluate latency.
	resp, err := client.Get(*baseURL + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, "flagbench: health check failed:", err)
		os.Exit(1)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "flagbench: health check returned %d\n", resp.StatusCode)
		os.Exit(1)
	}

	deadline := time.Now().Add(*duration)
	var total, okCount, errCount atomic.Int64
	var firstErr atomic.Value
	latencies := make([][]float64, *workers)
	start := time.Now()
	var wg sync.WaitGroup

	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			local := make([]float64, 0, 1024)
			var seq int
			for time.Now().Before(deadline) {
				seq++
				payload, _ := json.Marshal(map[string]string{
					"flagKey": *flagKey,
					"userKey": fmt.Sprintf("%s-%d-%d", *userPrefix, worker, seq),
				})
				req, err := http.NewRequest(http.MethodPost, *baseURL+"/api/evaluate", bytes.NewReader(payload))
				if err != nil {
					errCount.Add(1)
					continue
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+*apiKey)
				t0 := time.Now()
				res, err := client.Do(req)
				elapsed := time.Since(t0)
				total.Add(1)
				if err != nil {
					errCount.Add(1)
					firstErr.CompareAndSwap(nil, err.Error())
					continue
				}
				_, _ = io.Copy(io.Discard, res.Body)
				res.Body.Close()
				if res.StatusCode != http.StatusOK {
					errCount.Add(1)
					firstErr.CompareAndSwap(nil, fmt.Sprintf("HTTP %d", res.StatusCode))
					continue
				}
				okCount.Add(1)
				local = append(local, float64(elapsed.Microseconds())/1000.0)
			}
			latencies[worker] = local
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)

	var all []float64
	for _, l := range latencies {
		all = append(all, l...)
	}
	sort.Float64s(all)

	qps := float64(okCount.Load()) / elapsed.Seconds()
	fmt.Printf("flagforge evaluate load test\n")
	fmt.Printf("target: %s  flag: %s  workers: %d  duration: %.2fs\n", *baseURL, *flagKey, *workers, elapsed.Seconds())
	fmt.Printf("requests: %d  ok: %d  errors: %d  throughput: %.1f req/s\n", total.Load(), okCount.Load(), errCount.Load(), qps)
	fmt.Printf("latency ms  p50: %.3f  p95: %.3f  p99: %.3f  max: %.3f\n",
		percentile(all, 50), percentile(all, 95), percentile(all, 99), percentile(all, 100))
	if msg, _ := firstErr.Load().(string); msg != "" {
		fmt.Printf("first error: %s\n", msg)
		os.Exit(1)
	}
}
