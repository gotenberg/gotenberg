package gotenberg

import "strings"

// Closest returns the name a typo makes value of, whatever the case, or ""
// when none is near: two edits at most, one for a name of fewer than short
// letters. names must be sorted, so that a tie always gives the same answer.
func Closest(value string, names []string, short int) string {
	found, best := "", 3
	for _, name := range names {
		allowed := 2
		if len(name) < short {
			allowed = 1
		}

		distance := editDistance(strings.ToLower(value), strings.ToLower(name))
		if distance <= allowed && distance < best {
			found, best = name, distance
		}
	}

	return found
}

// editDistance returns the Levenshtein distance of a and b, where two letters
// swapped count as one edit. It stops early on lengths no typo explains.
func editDistance(a, b string) int {
	if len(a) > len(b)+2 || len(b) > len(a)+2 {
		return max(len(a), len(b))
	}

	before, previous := make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}

	for i := 1; i <= len(a); i++ {
		current := make([]int, len(b)+1)
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				current[j] = min(current[j], before[j-2]+1)
			}
		}
		before, previous = previous, current
	}

	return previous[len(b)]
}
