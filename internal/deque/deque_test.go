package deque

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// TestAgainstSlice makes the same random changes to a Deque and to a slice.
func TestAgainstSlice(t *testing.T) {
	var d Deque[int]
	var s []int
	for i := range 100_000 {
		op := rand.IntN(7)
		if i/5000%2 == 1 && op < 2 {
			op += 2 // pop more than push for a while
		}
		switch {
		case op == 0 || len(s) == 0:
			d.PushBack(i)
			s = append(s, i)
		case op == 1:
			d.PushFront(i)
			s = slices.Insert(s, 0, i)
		case op == 2:
			if got := d.PopBack(); got != s[len(s)-1] {
				t.Fatalf("PopBack = %d, want %d", got, s[len(s)-1])
			}
			s = s[:len(s)-1]
		case op == 3:
			if got := d.PopFront(); got != s[0] {
				t.Fatalf("PopFront = %d, want %d", got, s[0])
			}
			s = s[1:]
		case op == 4:
			at := rand.IntN(len(s) + 1)
			d.Insert(at, i)
			s = slices.Insert(s, at, i)
		case op == 5:
			at := rand.IntN(len(s))
			d.Set(at, i)
			s[at] = i
		case op == 6 && i%50 == 0:
			keep := func(v int) bool { return v%10 != 0 }
			d.Filter(keep)
			s = slices.DeleteFunc(s, func(v int) bool { return !keep(v) })
		}
		if d.Len() != len(s) {
			t.Fatalf("Len = %d, want %d", d.Len(), len(s))
		}
		if i%10 != 0 {
			continue
		}
		for j, want := range s {
			if got := d.At(j); got != want {
				t.Fatalf("At(%d) = %d, want %d", j, got, want)
			}
		}
	}
}
