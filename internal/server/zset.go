package server

import (
	"strings"

	"github.com/Luppole/MiniRedis/internal/dict"
	"github.com/Luppole/MiniRedis/internal/skiplist"
)

// zset is a sorted set. The table finds the score of a member, and the list
// keeps the members in order.
type zset struct {
	scores *dict.Dict[float64]
	order  *skiplist.List
}

func newZset() *zset {
	return &zset{scores: dict.New[float64](), order: skiplist.New()}
}

// size works on a nil *zset, which is what a missing key gives.
func (z *zset) size() int {
	if z == nil {
		return 0
	}
	return z.scores.Len()
}

func (z *zset) score(member string) (float64, bool) {
	if z == nil {
		return 0, false
	}
	return z.scores.Get(member)
}

// set adds a member or changes its score.
func (z *zset) set(member string, score float64) {
	if old, exists := z.scores.Get(member); exists {
		if old == score {
			return
		}
		z.order.Delete(old, member)
	}
	z.scores.Set(member, score)
	z.order.Insert(score, member)
}

func (z *zset) remove(member string) bool {
	score, exists := z.score(member)
	if exists {
		z.scores.Delete(member)
		z.order.Delete(score, member)
	}
	return exists
}

// interval selects a part of a sorted set. Because the set is sorted, the part
// always starts after all members that are below it, and ends with the last one
// that is not above it.
type interval struct {
	below func(*skiplist.Node) bool
	above func(*skiplist.Node) bool
}

// ranks returns the interval as the half-open range of ranks [from, to).
func (z *zset) ranks(in interval) (from, to int) {
	if z == nil {
		return 0, 0
	}
	from = z.order.Count(in.below)
	to = z.order.Count(func(n *skiplist.Node) bool { return !in.above(n) })
	return from, max(from, to)
}

const (
	errScoreRange = "ERR min or max is not a float"
	errLexRange   = "ERR min or max not valid string range item"
)

// scoreInterval parses bounds such as 1.5, (1.5 and +inf.
func scoreInterval(low, high string) (interval, bool) {
	lowText, lowOpen := strings.CutPrefix(low, "(")
	highText, highOpen := strings.CutPrefix(high, "(")
	minimum, ok1 := parseFloat(lowText)
	maximum, ok2 := parseFloat(highText)
	return interval{
		below: func(n *skiplist.Node) bool {
			return n.Score < minimum || lowOpen && n.Score == minimum
		},
		above: func(n *skiplist.Node) bool {
			return n.Score > maximum || highOpen && n.Score == maximum
		},
	}, ok1 && ok2
}

// lexInterval parses bounds such as [a, (a, - and +. It is meant for sets in
// which all scores are the same.
func lexInterval(low, high string) (interval, bool) {
	compareLow, ok1 := lexBound(low)
	compareHigh, ok2 := lexBound(high)
	return interval{
		below: func(n *skiplist.Node) bool { return compareLow(n.Member, true) < 0 },
		above: func(n *skiplist.Node) bool { return compareHigh(n.Member, false) > 0 },
	}, ok1 && ok2
}

// lexBound returns a function that compares a member to a bound. A member equal
// to an open bound is outside of the interval, which is below a lower bound and
// above an upper one.
func lexBound(s string) (compare func(member string, lower bool) int, ok bool) {
	constant := func(result int) func(string, bool) int {
		return func(string, bool) int { return result }
	}
	switch {
	case s == "-":
		return constant(1), true
	case s == "+":
		return constant(-1), true
	case strings.HasPrefix(s, "["):
		return func(member string, _ bool) int { return strings.Compare(member, s[1:]) }, true
	case strings.HasPrefix(s, "("):
		return func(member string, lower bool) int {
			if member != s[1:] {
				return strings.Compare(member, s[1:])
			}
			if lower {
				return -1
			}
			return 1
		}, true
	}
	return constant(0), false
}
