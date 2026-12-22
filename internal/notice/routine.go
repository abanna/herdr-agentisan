package notice

import (
	"slices"
	"strings"
)

// ValidSkip accepts only fixed GitHub signals, each at most once.
func ValidSkip(skip []string) bool {
	for i, k := range skip {
		if slices.Contains(skip[:i], k) || (Kind(k) != CIPassed && Kind(k) != Approved) {
			return false
		}
	}
	return true
}

// Routine checks a daemon post against a validated skip list.
// Every part of a split notice wakes the boss.
func Routine(skip []string, kind, body string) bool {
	return slices.Contains(skip, kind) && !strings.HasPrefix(body, "(part ")
}
