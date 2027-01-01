// Package glob matches strings against the patterns that KEYS and PSUBSCRIBE
// accept.
package glob

// Match reports whether s matches the whole pattern. The syntax is * for any
// text, ? for one byte, [abc], [a-z] and [^a] for sets, and \ to escape.
//
// It remembers only the most recent star. Going back to an earlier one can
// never help, so the time is bounded by len(pattern) * len(s), while a
// recursive matcher can take exponential time on a pattern such as *a*a*a*b.
func Match(pattern, s string) bool {
	p, i := 0, 0
	star, resume := -1, 0
	for i < len(s) {
		if p < len(pattern) && pattern[p] == '*' {
			star, resume = p, i
			p++
			continue
		}
		if p < len(pattern) {
			if ok, width := matchOne(pattern[p:], s[i]); ok {
				p += width
				i++
				continue
			}
		}
		if star < 0 {
			return false
		}
		resume++
		p, i = star+1, resume
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// matchOne matches c against the first element of a pattern, and returns the
// length of that element.
func matchOne(pattern string, c byte) (ok bool, width int) {
	switch pattern[0] {
	case '?':
		return true, 1
	case '[':
		return matchSet(pattern, c)
	case '\\':
		if len(pattern) > 1 {
			return pattern[1] == c, 2
		}
	}
	return pattern[0] == c, 1
}

func matchSet(pattern string, c byte) (ok bool, width int) {
	i := 1
	negate := i < len(pattern) && pattern[i] == '^'
	if negate {
		i++
	}
	found := false
	for i < len(pattern) && pattern[i] != ']' {
		if pattern[i] == '\\' && i+1 < len(pattern) {
			i++
			found = found || pattern[i] == c
			i++
			continue
		}
		low, high := pattern[i], pattern[i]
		if i+2 < len(pattern) && pattern[i+1] == '-' {
			high = pattern[i+2]
			i += 2
		}
		if low > high {
			low, high = high, low
		}
		found = found || low <= c && c <= high
		i++
	}
	if i < len(pattern) {
		i++ // the closing bracket
	}
	return found != negate, i
}
