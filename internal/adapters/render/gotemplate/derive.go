package gotemplate

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"text/template"
)

// syntheticInstallationID is the id release verify renders with, so a template
// calling a seeded function renders the same output on every run.
const syntheticInstallationID = "00000000-0000-0000-0000-000000000000"

// derivedFuncs are the functions whose values derive from the installation id
// (RFC 0065). The derivation is written down in RFC 0065 §5.2 and pinned by
// literal values in the tests: a change here moves every installation's
// schedule at once, so it must never happen by accident.
func derivedFuncs(id string) template.FuncMap {
	// draw is the first eight bytes of HMAC-SHA256, keyed by the installation
	// id, over msg, as a big-endian unsigned integer.
	draw := func(fn, key, msg string) (uint64, error) {
		if key == "" {
			return 0, fmt.Errorf("%s needs a key, which names the value", fn)
		}
		if id == "" {
			return 0, fmt.Errorf("%s %q has no installation id to derive from", fn, key)
		}
		mac := hmac.New(sha256.New, []byte(id))
		mac.Write([]byte(msg))
		return binary.BigEndian.Uint64(mac.Sum(nil)[:8]), nil
	}

	return template.FuncMap{
		"hash": func(s string) string {
			sum := sha256.Sum256([]byte(s))
			return hex.EncodeToString(sum[:])
		},
		"pick": func(key string, list []string) (string, error) {
			n, err := draw("pick", key, key)
			if err != nil {
				return "", err
			}
			if len(list) == 0 {
				return "", fmt.Errorf("pick %q has an empty list to pick from", key)
			}
			return list[n%uint64(len(list))], nil
		},
		"shuffle": func(key string, list []string) ([]string, error) {
			if _, err := draw("shuffle", key, key); err != nil {
				return nil, err
			}
			if len(list) == 0 {
				return nil, fmt.Errorf("shuffle %q has an empty list to shuffle", key)
			}
			out := append([]string(nil), list...)
			// Fisher–Yates from the end: position i swaps with n_i mod
			// (i + 1), where n_i is the draw over key, a NUL byte and i
			// in decimal ASCII.
			for i := len(out) - 1; i > 0; i-- {
				n, _ := draw("shuffle", key, key+"\x00"+strconv.Itoa(i))
				j := n % uint64(i+1)
				out[i], out[j] = out[j], out[i]
			}
			return out, nil
		},
		"intRange": func(key string, lo, hi any) (int, error) {
			n, err := draw("intRange", key, key)
			if err != nil {
				return 0, err
			}
			low, err := bound(key, "min", lo)
			if err != nil {
				return 0, err
			}
			high, err := bound(key, "max", hi)
			if err != nil {
				return 0, err
			}
			if low > high {
				return 0, fmt.Errorf("intRange %q has min %d above max %d", key, low, high)
			}
			// Both ends included. A span of the whole int range wraps to
			// zero, and every draw is then in range as it is.
			span := uint64(high-low) + 1 //nolint:gosec // high >= low, so the difference is the span in two's complement
			if span == 0 {
				return low + int(n), nil //nolint:gosec // wraps by design over the whole range
			}
			return low + int(n%span), nil //nolint:gosec // n%span fits: span is at most the range
		},
	}
}

// bound reads one of intRange's bounds as the template hands it: an integer of
// any width, a float with no fraction, or a string holding an integer, since
// parameters are strings.
func bound(key, which string, v any) (int, error) {
	bad := func() (int, error) {
		return 0, fmt.Errorf("intRange %q takes an integer for %s, and got %v", key, which, v)
	}
	switch x := v.(type) {
	case int:
		return x, nil
	case int8:
		return int(x), nil
	case int16:
		return int(x), nil
	case int32:
		return int(x), nil
	case int64:
		return int(x), nil
	case uint:
		if uint64(x) > math.MaxInt {
			return bad()
		}
		return int(x), nil
	case uint8:
		return int(x), nil
	case uint16:
		return int(x), nil
	case uint32:
		return int(x), nil
	case uint64:
		if x > math.MaxInt {
			return bad()
		}
		return int(x), nil
	case float64:
		// The upper end is exclusive: float64(math.MaxInt) rounds up to
		// 2^63, which no int holds, while -float64(math.MinInt) is exact.
		if x != math.Trunc(x) || x >= -float64(math.MinInt) || x < math.MinInt {
			return bad()
		}
		return int(x), nil
	case string:
		n, err := strconv.Atoi(x)
		if err != nil {
			return bad()
		}
		return n, nil
	}
	return bad()
}
