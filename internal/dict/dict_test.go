package dict

import (
	"math/rand/v2"
	"strconv"
	"testing"
)

// TestAgainstMap makes the same random changes to a Dict and to a Go map.
func TestAgainstMap(t *testing.T) {
	d, m := New[int](), make(map[string]int)
	for i := range 200_000 {
		key := strconv.Itoa(rand.IntN(2000))
		// Grow for a while, then shrink for a while.
		if grow := i/20_000%2 == 0; rand.IntN(10) < 3 == grow {
			_, had := m[key]
			if d.Delete(key) != had {
				t.Fatalf("Delete(%s) did not return %v", key, had)
			}
			delete(m, key)
		} else {
			_, had := m[key]
			if d.Set(key, i) == had {
				t.Fatalf("Set(%s) returned %v", key, had)
			}
			m[key] = i
		}
		if d.Len() != len(m) {
			t.Fatalf("Len is %d, want %d", d.Len(), len(m))
		}
	}
	for key, want := range m {
		if got, ok := d.Get(key); !ok || got != want {
			t.Errorf("Get(%s) = %d, %v, want %d", key, got, ok, want)
		}
	}
	for key := range d.All() {
		if _, ok := m[key]; !ok {
			t.Errorf("unexpected key %s", key)
		}
	}
}

func TestNil(t *testing.T) {
	var d *Dict[int]
	if d.Len() != 0 || d.Has("a") || d.Delete("a") || len(d.Keys()) != 0 || d.Scan(0, 10, nil) != 0 {
		t.Error("a nil Dict is not empty")
	}
}

// TestScanWhileChanging checks the promise of Scan: an entry that is there all
// the time is visited, whatever happens to the others.
func TestScanWhileChanging(t *testing.T) {
	for range 200 {
		d := New[bool]()
		for i := range 500 {
			d.Set(strconv.Itoa(i), i%5 == 0) // a fifth of them stay
		}
		seen := make(map[string]bool)
		cursor := uint64(0)
		for calls := 0; ; calls++ {
			cursor = d.Scan(cursor, 1+rand.IntN(20), func(key string, _ bool) { seen[key] = true })
			if cursor == 0 {
				break
			}
			for range rand.IntN(30) {
				if key, stays := d.Random(); !stays {
					d.Delete(key)
				}
			}
			for i := range rand.IntN(10) {
				d.Set("new"+strconv.Itoa(1000*calls+i), false)
			}
		}
		for i := 0; i < 500; i += 5 {
			if !seen[strconv.Itoa(i)] {
				t.Fatalf("the scan missed %d", i)
			}
		}
	}
}
