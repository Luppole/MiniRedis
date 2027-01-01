// Package skiplist provides the ordered half of a sorted set: members sorted by
// score, with fast lookup by score, by member and by rank.
package skiplist

import "math/rand/v2"

const maxLevel = 32

// Node is a member of the list.
type Node struct {
	Member string
	Score  float64

	prev  *Node
	links []link
}

// link is a pointer to a later node. The span counts how many positions it
// skips, and adding up spans along a search path gives a rank.
//
// The score repeats the one of the next node. A search looks at many nodes that
// it does not move to, and in a large list each of them is a cache miss. With
// the score at hand, most of them do not have to be touched.
type link struct {
	next  *Node
	score float64
	span  int
}

// before reports whether the next node exists and comes before a member.
func (l *link) before(score float64, member string) bool {
	return l.next != nil && (l.score < score || l.score == score && l.next.Member < member)
}

// Next returns the following node, or nil.
func (n *Node) Next() *Node { return n.links[0].next }

// Prev returns the preceding node, or nil.
func (n *Node) Prev() *Node { return n.prev }

// List is sorted by score, and by member where scores are equal.
type List struct {
	head  *Node
	tail  *Node
	level int
	n     int
}

// New returns an empty List.
func New() *List {
	return &List{head: &Node{links: make([]link, maxLevel)}, level: 1}
}

// Len returns the number of members.
func (l *List) Len() int { return l.n }

// randomLevel gives each level a quarter of the nodes of the one below.
func randomLevel() int {
	level := 1
	for level < maxLevel && rand.Uint32()&3 == 0 {
		level++
	}
	return level
}

// Insert adds a member, which must not be in the list yet.
func (l *List) Insert(score float64, member string) {
	var before [maxLevel]*Node // the last node before the new one, per level
	var rank [maxLevel]int     // the rank of that node, counting the head as 0

	x, r := l.head, 0
	for i := l.level - 1; i >= 0; i-- {
		for x.links[i].before(score, member) {
			r += x.links[i].span
			x = x.links[i].next
		}
		before[i], rank[i] = x, r
	}

	level := randomLevel()
	for i := l.level; i < level; i++ {
		before[i] = l.head
		l.head.links[i].span = l.n
	}
	l.level = max(l.level, level)

	node := &Node{Member: member, Score: score, links: make([]link, level)}
	for i := range level {
		p := &before[i].links[i]
		left := rank[0] - rank[i]
		node.links[i] = link{p.next, p.score, p.span - left}
		*p = link{node, score, left + 1}
	}
	for i := level; i < l.level; i++ {
		before[i].links[i].span++
	}

	if before[0] != l.head {
		node.prev = before[0]
	}
	if next := node.Next(); next != nil {
		next.prev = node
	} else {
		l.tail = node
	}
	l.n++
}

// Delete removes a member and reports whether it was there with that score.
func (l *List) Delete(score float64, member string) bool {
	var before [maxLevel]*Node
	x := l.head
	for i := l.level - 1; i >= 0; i-- {
		for x.links[i].before(score, member) {
			x = x.links[i].next
		}
		before[i] = x
	}
	node := x.Next()
	if node == nil || node.Score != score || node.Member != member {
		return false
	}

	for i := range l.level {
		p := &before[i].links[i]
		if p.next == node {
			*p = link{node.links[i].next, node.links[i].score, p.span + node.links[i].span - 1}
		} else {
			p.span--
		}
	}
	if next := node.Next(); next != nil {
		next.prev = node.prev
	} else {
		l.tail = node.prev
	}
	for l.level > 1 && l.head.links[l.level-1].next == nil {
		l.level--
	}
	l.n--
	return true
}

// Count returns how many nodes, from the start of the list, satisfy before. It
// must hold for some prefix of the list and for nothing after it. The result is
// also the rank of the first node that does not satisfy it.
func (l *List) Count(before func(*Node) bool) int {
	x, r := l.head, 0
	for i := l.level - 1; i >= 0; i-- {
		for next := x.links[i].next; next != nil && before(next); next = x.links[i].next {
			r += x.links[i].span
			x = next
		}
	}
	return r
}

// Rank returns the position of a member, counting from 0.
func (l *List) Rank(score float64, member string) int {
	x, r := l.head, 0
	for i := l.level - 1; i >= 0; i-- {
		for x.links[i].before(score, member) {
			r += x.links[i].span
			x = x.links[i].next
		}
	}
	return r
}

// At returns the node with the given rank, or nil if it is out of range.
func (l *List) At(rank int) *Node {
	if rank < 0 || rank >= l.n {
		return nil
	}
	if rank == l.n-1 {
		return l.tail
	}
	x, left := l.head, rank+1
	for i := l.level - 1; i >= 0; i-- {
		for x.links[i].next != nil && x.links[i].span <= left {
			left -= x.links[i].span
			x = x.links[i].next
		}
		if left == 0 {
			break
		}
	}
	return x
}
