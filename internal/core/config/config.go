// Package config defines platform-neutral application configuration models,
// defaults, normalization, and parsing helpers. Persistence layers (for
// example the Windows registry store) read and write these types without
// leaking platform APIs into shared core packages.
package config

import (
	"strconv"
	"strings"
)

// DefaultInputDeviceID is the sentinel device ID meaning "follow the system
// default input device" (WAVE_MAPPER on Windows).
const DefaultInputDeviceID uint32 = 0xFFFFFFFF

// ParseInt parses a trimmed integer value, returning def when parsing fails or
// the parsed value falls outside [min, max].
func ParseInt(raw string, def, min, max int) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < min || v > max {
		return def
	}
	return v
}

// ParseOptionalInt parses a trimmed integer without range validation. The
// second result is false when the value is not a valid integer.
func ParseOptionalInt(raw string) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, false
	}
	return v, true
}

// ParseBool parses 1/true/yes/on and 0/false/no/off case-insensitively,
// returning def for anything else.
func ParseBool(raw string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

// FormatBool serializes a boolean using the persisted "1"/"0" convention.
func FormatBool(v bool) string {
	if v {
		return "1"
	}
	return "0"
}
