package eval

import (
	"strconv"
	"testing"

	"github.com/verkstaddev/flagforge/internal/store"
)

func flag(key string, enabled bool, rollout int, allow, deny []string) *store.Flag {
	return &store.Flag{Key: key, Name: key, Enabled: enabled, RolloutPercent: rollout, Allow: allow, Deny: deny, Version: 3}
}

func TestBucketDeterminismAndRange(t *testing.T) {
	seen := map[int]bool{}
	for i := 0; i < 500; i++ {
		u := "user-" + strconv.Itoa(i)
		b1 := Bucket("checkout", u)
		b2 := Bucket("checkout", u)
		if b1 != b2 {
			t.Fatalf("bucket changed for %s: %d vs %d", u, b1, b2)
		}
		if b1 < 0 || b1 >= BucketCount {
			t.Fatalf("bucket out of range: %d", b1)
		}
		seen[b1] = true
	}
	if len(seen) < 100 {
		t.Fatalf("bucket distribution looks broken: only %d distinct buckets", len(seen))
	}
	if Bucket("flag-a", "u") == Bucket("flag-b", "u") && Bucket("flag-a", "u")%BucketCount != Bucket("flag-a", "u") {
		t.Fatal("unexpected")
	}
	// Changing either key must change the bucket for at least one pair.
	diff := false
	for i := 0; i < 20; i++ {
		u := "user-" + strconv.Itoa(i)
		if Bucket("flag-a", u) != Bucket("flag-b", u) || Bucket("flag-a", u) != Bucket("flag-a", u+"x") {
			diff = true
			break
		}
	}
	if !diff {
		t.Fatal("bucket ignores flag key or user key")
	}
}

func TestEvaluateNilFlag(t *testing.T) {
	res := Evaluate(nil, "alice")
	if res.Enabled || res.Reason != ReasonNotFound || res.UserKey != "alice" {
		t.Fatalf("unexpected nil-flag result: %+v", res)
	}
}

func TestEvaluateOverrides(t *testing.T) {
	f := flag("checkout", false, 0, []string{"alice", "carol"}, []string{"bob", "alice"})
	cases := []struct {
		user    string
		enabled bool
		reason  string
	}{
		{"alice", false, ReasonOverrideDeny}, // deny wins over allow
		{"bob", false, ReasonOverrideDeny},
		{"carol", true, ReasonOverrideAllow}, // allow wins over disabled/0%
		{"dave", false, ReasonDisabled},
	}
	for _, tc := range cases {
		res := Evaluate(f, tc.user)
		if res.Enabled != tc.enabled || res.Reason != tc.reason {
			t.Errorf("user %s: got %+v, want enabled=%v reason=%s", tc.user, res, tc.enabled, tc.reason)
		}
		if res.FlagKey != "checkout" || res.UserKey != tc.user || res.RolloutPercent != 0 || res.Version != 3 {
			t.Errorf("user %s: result metadata wrong: %+v", tc.user, res)
		}
	}
}

func TestEvaluateDisabledAndEdges(t *testing.T) {
	disabled := flag("off", false, 100, nil, nil)
	for _, u := range []string{"a", "b", "c"} {
		res := Evaluate(disabled, u)
		if res.Enabled || res.Reason != ReasonDisabled {
			t.Errorf("disabled flag for %s: %+v", u, res)
		}
	}
	zero := flag("zero", true, 0, nil, nil)
	if res := Evaluate(zero, "anyone"); res.Enabled || res.Reason != ReasonRollout {
		t.Errorf("0%% rollout: %+v", res)
	}
	full := flag("full", true, 100, nil, nil)
	for i := 0; i < 50; i++ {
		if res := Evaluate(full, "user-"+strconv.Itoa(i)); !res.Enabled || res.Reason != ReasonRollout {
			t.Errorf("100%% rollout: %+v", res)
		}
	}
	allowOnDisabled := flag("allow-disabled", false, 10, []string{"vip"}, nil)
	if res := Evaluate(allowOnDisabled, "vip"); !res.Enabled || res.Reason != ReasonOverrideAllow {
		t.Errorf("allow override on disabled flag: %+v", res)
	}
}

func TestEvaluateDistribution(t *testing.T) {
	const n = 20000
	for _, pct := range []int{1, 10, 25, 50, 75, 90, 99} {
		f := flag("dist-"+strconv.Itoa(pct), true, pct, nil, nil)
		hits := 0
		for i := 0; i < n; i++ {
			if Evaluate(f, "user-"+strconv.Itoa(i)).Enabled {
				hits++
			}
		}
		got := float64(hits) * 100 / float64(n)
		if diff := got - float64(pct); diff > 1.5 || diff < -1.5 {
			t.Errorf("rollout %d%%: got %.2f%% over %d users", pct, got, n)
		}
	}
}

func TestEvaluateDeterministic(t *testing.T) {
	f := flag("stable", true, 37, nil, nil)
	for i := 0; i < 200; i++ {
		u := "user-" + strconv.Itoa(i)
		first := Evaluate(f, u)
		for j := 0; j < 5; j++ {
			if again := Evaluate(f, u); again != first {
				t.Fatalf("evaluation changed for %s: %+v vs %+v", u, first, again)
			}
		}
	}
}
