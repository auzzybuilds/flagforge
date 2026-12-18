// Package eval implements deterministic percentage rollout for feature flags.
package eval

import (
	"hash/fnv"

	"github.com/auzzybuilds/flagforge/internal/store"
)

// BucketCount is the size of the deterministic hash space (0..9999).
const BucketCount = 10000

// Reasons returned by Evaluate.
const (
	ReasonOverrideAllow = "override_allow"
	ReasonOverrideDeny  = "override_deny"
	ReasonRollout       = "rollout"
	ReasonDisabled      = "disabled"
	ReasonNotFound      = "not_found"
)

// Result is the outcome of evaluating a flag for a user.
type Result struct {
	FlagKey        string `json:"flagKey"`
	UserKey        string `json:"userKey"`
	Enabled        bool   `json:"enabled"`
	Reason         string `json:"reason"`
	RolloutPercent int    `json:"rolloutPercent"`
	Version        int    `json:"version,omitempty"`
}

// Bucket maps a flag key and user key to a stable bucket in [0, BucketCount).
func Bucket(flagKey, userKey string) int {
	h := fnv.New64a()
	_, _ = h.Write([]byte(flagKey))
	_, _ = h.Write([]byte{':'})
	_, _ = h.Write([]byte(userKey))
	return int(h.Sum64() % BucketCount)
}

// Evaluate computes the flag state for a user. Precedence is: deny override,
// allow override, disabled switch, then percentage rollout. A nil flag yields
// a not_found result with enabled=false.
func Evaluate(f *store.Flag, userKey string) Result {
	if f == nil {
		return Result{FlagKey: "", UserKey: userKey, Enabled: false, Reason: ReasonNotFound}
	}
	res := Result{
		FlagKey:        f.Key,
		UserKey:        userKey,
		RolloutPercent: f.RolloutPercent,
		Version:        f.Version,
	}
	for _, u := range f.Deny {
		if u == userKey {
			res.Reason = ReasonOverrideDeny
			return res
		}
	}
	for _, u := range f.Allow {
		if u == userKey {
			res.Enabled = true
			res.Reason = ReasonOverrideAllow
			return res
		}
	}
	if !f.Enabled {
		res.Reason = ReasonDisabled
		return res
	}
	res.Reason = ReasonRollout
	if f.RolloutPercent >= 100 {
		res.Enabled = true
		return res
	}
	if f.RolloutPercent <= 0 {
		return res
	}
	res.Enabled = Bucket(f.Key, userKey) < f.RolloutPercent*(BucketCount/100)
	return res
}
