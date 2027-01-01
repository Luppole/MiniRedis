package skiplist

import (
	"cmp"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"
)

type item struct {
	score  float64
	member string
}

func compare(a, b item) int {
	return cmp.Or(cmp.Compare(a.score, b.score), cmp.Compare(a.member, b.member))
}

// TestAgainstSlice makes the same random changes to a List and to a sorted
// slice. There are few different scores, so that many members are tied.
func TestAgainstSlice(t *testing.T) {
	l := New()
	var s []item
	for i := range 20_000 {
		it := item{float64(rand.IntN(20)), strconv.Itoa(rand.IntN(50))}
		at, exists := slices.BinarySearchFunc(s, it, compare)
		if exists != l.Delete(it.score, it.member) {
			t.Fatalf("Delete(%v) did not return %v", it, exists)
		}
		if exists {
			s = slices.Delete(s, at, at+1)
		} else {
			l.Insert(it.score, it.member)
			s = slices.Insert(s, at, it)
		}
		if i%50 == 0 {
			check(t, l, s)
		}
	}
	for _, it := range s {
		l.Delete(it.score, it.member)
	}
	check(t, l, nil)
}

func check(t *testing.T, l *List, want []item) {
	t.Helper()
	if l.Len() != len(want) {
		t.Fatalf("Len = %d, want %d", l.Len(), len(want))
	}
	var prev *Node
	node := l.At(0)
	for i, it := range want {
		if node == nil || node.Score != it.score || node.Member != it.member {
			t.Fatalf("node %d is %v, want %v", i, node, it)
		}
		if node.Prev() != prev {
			t.Fatalf("node %d has the wrong predecessor", i)
		}
		if l.At(i) != node {
			t.Fatalf("At(%d) is wrong", i)
		}
		if rank := l.Rank(it.score, it.member); rank != i {
			t.Fatalf("Rank(%v) = %d, want %d", it, rank, i)
		}
		prev, node = node, node.Next()
	}
	if node != nil || l.At(-1) != nil || l.At(len(want)) != nil {
		t.Fatal("there are nodes after the end")
	}
}

func BenchmarkInsertDelete(b *testing.B) {
	l := New()
	for i := range 100_000 {
		l.Insert(rand.Float64(), strconv.Itoa(i))
	}
	for b.Loop() {
		score := rand.Float64()
		l.Insert(score, "x")
		l.Delete(score, "x")
	}
}
