package configsrc

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// EnvCacheMaxAge overrides how old a cached copy may be and still be served
// when the server is unavailable: a Go duration ("72h") or whole days ("10d").
const EnvCacheMaxAge = "ENVMGR_CONFIG_CACHE_MAX_AGE"

// DefaultCacheMaxAge is the max age of a cached copy.
const DefaultCacheMaxAge = 7 * 24 * time.Hour

// CacheNearExpiry is the share of the max age past which the fallback
// warning says the copy expires soon.
const CacheNearExpiry = 0.8

// CacheMaxAge is $ENVMGR_CONFIG_CACHE_MAX_AGE, or DefaultCacheMaxAge when it
// is unset, invalid, zero or negative.
func CacheMaxAge() time.Duration {
	if d, ok := parseMaxAge(os.Getenv(EnvCacheMaxAge)); ok {
		return d
	}
	return DefaultCacheMaxAge
}

// parseMaxAge reads a Go duration or "<N>d" (N whole days); ok is false for
// anything else, an overflow, or a value that is not positive.
func parseMaxAge(v string) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if days, isDays := strings.CutSuffix(v, "d"); isDays {
		n, err := strconv.ParseInt(days, 10, 64)
		if err != nil || n <= 0 || n > math.MaxInt64/int64(24*time.Hour) {
			return 0, false
		}
		return time.Duration(n) * 24 * time.Hour, true
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

// CacheAge is how old a copy fetched at fetchedAt is at now; never negative
// (a clock set back reads as just fetched).
func CacheAge(fetchedAt, now time.Time) time.Duration {
	return max(now.Sub(fetchedAt), 0)
}

// CacheNearlyExpired reports whether age is past CacheNearExpiry of maxAge.
func CacheNearlyExpired(age, maxAge time.Duration) bool {
	return float64(age) > CacheNearExpiry*float64(maxAge)
}

// FormatAge words a duration for a message, rounded down: "less than a
// minute", "12m", "5h 3m", "2d 4h".
func FormatAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int64(d/time.Minute))
	case d < 24*time.Hour:
		return joinUnits(int64(d/time.Hour), "h", int64(d%time.Hour/time.Minute), "m")
	}
	return joinUnits(int64(d/(24*time.Hour)), "d", int64(d%(24*time.Hour)/time.Hour), "h")
}

func joinUnits(big int64, bigUnit string, small int64, smallUnit string) string {
	if small == 0 {
		return fmt.Sprintf("%d%s", big, bigUnit)
	}
	return fmt.Sprintf("%d%s %d%s", big, bigUnit, small, smallUnit)
}
