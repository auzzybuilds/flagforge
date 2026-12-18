package server

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Metrics stores small hand-written Prometheus counters.
type Metrics struct {
	mu    sync.Mutex
	http  map[string]uint64
	evals map[string]uint64
}

func newMetrics() *Metrics {
	return &Metrics{http: map[string]uint64{}, evals: map[string]uint64{}}
}

func (m *Metrics) incHTTP(method, route string, status int) {
	key := method + "|" + route + "|" + fmt.Sprintf("%d", status)
	m.mu.Lock()
	m.http[key]++
	m.mu.Unlock()
}

func (m *Metrics) incEval(enabled bool) {
	key := fmt.Sprintf("%t", enabled)
	m.mu.Lock()
	m.evals[key]++
	m.mu.Unlock()
}

// evalCount returns the total number of evaluations recorded.
func (m *Metrics) evalCount() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var total uint64
	for _, v := range m.evals {
		total += v
	}
	return total
}

func promEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return r.Replace(s)
}

// Render returns the metrics in Prometheus text exposition format.
func (m *Metrics) Render(flagsTotal, sseSubscribers int) string {
	m.mu.Lock()
	httpLines := make([]string, 0, len(m.http))
	for key, count := range m.http {
		parts := strings.SplitN(key, "|", 3)
		httpLines = append(httpLines, fmt.Sprintf(
			"http_requests_total{method=%q,route=%q,status=%q} %d",
			promEscape(parts[0]), promEscape(parts[1]), promEscape(parts[2]), count,
		))
	}
	evalLines := make([]string, 0, len(m.evals))
	var evalTotal uint64
	for enabled, count := range m.evals {
		evalTotal += count
		evalLines = append(evalLines, fmt.Sprintf(
			"flag_evaluations_total{enabled=%q} %d", promEscape(enabled), count,
		))
	}
	m.mu.Unlock()
	sort.Strings(httpLines)
	sort.Strings(evalLines)

	var b strings.Builder
	b.WriteString("# HELP http_requests_total HTTP requests handled by method, route pattern and status.\n")
	b.WriteString("# TYPE http_requests_total counter\n")
	for _, line := range httpLines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString("# HELP flag_evaluations_total Feature flag evaluations by result.\n")
	b.WriteString("# TYPE flag_evaluations_total counter\n")
	for _, line := range evalLines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString("# HELP flags_total Number of feature flags.\n")
	b.WriteString("# TYPE flags_total gauge\n")
	b.WriteString(fmt.Sprintf("flags_total %d\n", flagsTotal))
	b.WriteString("# HELP sse_subscribers Number of connected dashboard event streams.\n")
	b.WriteString("# TYPE sse_subscribers gauge\n")
	b.WriteString(fmt.Sprintf("sse_subscribers %d\n", sseSubscribers))
	_ = evalTotal
	return b.String()
}
