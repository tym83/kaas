package kube

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// DefaultMaxBytes is the default output cap per tool call.
const DefaultMaxBytes = 64 << 10

// Truncate caps out at maxBytes. With keepTail it keeps the end (logs, dmesg),
// otherwise the beginning. A note with the original size is appended or
// prepended, and the cut never splits a UTF-8 sequence.
func Truncate(out []byte, maxBytes int, keepTail bool) string {
	if maxBytes <= 0 || len(out) <= maxBytes {
		return string(out)
	}
	if keepTail {
		start := len(out) - maxBytes
		for start < len(out) && !utf8.RuneStart(out[start]) {
			start++
		}
		return fmt.Sprintf("[truncated: showing the last %d of %d bytes]\n", len(out)-start, len(out)) + string(out[start:])
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(out[end]) {
		end--
	}
	return string(out[:end]) + fmt.Sprintf("\n[truncated: showing the first %d of %d bytes]", end, len(out))
}

// LastLines returns the last n lines of s.
func LastLines(s string, n int) string {
	if n <= 0 {
		return s
	}
	trimmed := strings.TrimRight(s, "\n")
	idx := len(trimmed)
	for i := 0; i < n; i++ {
		j := strings.LastIndexByte(trimmed[:idx], '\n')
		if j < 0 {
			return s
		}
		idx = j
	}
	return trimmed[idx+1:] + "\n"
}
