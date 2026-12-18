package eval

import (
	"strconv"
	"testing"

	"github.com/auzzybuilds/flagforge/internal/store"
)

func BenchmarkEvaluate(b *testing.B) {
	f := &store.Flag{
		Key: "benchmark-flag", Name: "Benchmark", Enabled: true, RolloutPercent: 50,
		Allow: []string{"vip-1", "vip-2"}, Deny: []string{"blocked-1"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Evaluate(f, "user-12345")
	}
}

func BenchmarkEvaluateParallel(b *testing.B) {
	f := &store.Flag{Key: "benchmark-flag", Enabled: true, RolloutPercent: 50}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			_ = Evaluate(f, "user-"+strconv.Itoa(i%1000))
			i++
		}
	})
}

func BenchmarkBucket(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Bucket("checkout-redesign", "user-12345")
	}
}
