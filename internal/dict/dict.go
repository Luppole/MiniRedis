// Package dict provides a string-keyed hash table that can also be sampled and
// scanned, which a Go map cannot do.
package dict

import "math/rand/v2"

const minShrink = 64

type entry[V any] struct {
	key   string
	value V
}

// Dict keeps its entries in a dense slice and uses a map from key to position
// to find them. Deleting an entry moves the last one into the gap.
//
// The slice makes two things cheap: picking a uniformly random entry, and
// resuming a scan from nothing but a number. See Scan for how the second one
// stays correct while the table changes.
//
// The read methods work on a nil *Dict, which behaves as an empty one.
type Dict[V any] struct {
	index   map[string]int
	entries []entry[V]
}

// New returns an empty Dict.
func New[V any]() *Dict[V] {
	return &Dict[V]{index: make(map[string]int)}
}

// Len returns the number of entries.
func (d *Dict[V]) Len() int {
	if d == nil {
		return 0
	}
	return len(d.entries)
}

// Get returns the value stored for key.
func (d *Dict[V]) Get(key string) (value V, ok bool) {
	if d == nil {
		return value, false
	}
	i, ok := d.index[key]
	if !ok {
		return value, false
	}
	return d.entries[i].value, true
}

// Has reports whether key is present.
func (d *Dict[V]) Has(key string) bool {
	_, ok := d.Get(key)
	return ok
}

// Set stores a value and reports whether the key is new.
func (d *Dict[V]) Set(key string, value V) bool {
	if i, ok := d.index[key]; ok {
		d.entries[i].value = value
		return false
	}
	d.index[key] = len(d.entries)
	d.entries = append(d.entries, entry[V]{key, value})
	return true
}

// Delete removes a key and reports whether it was present.
func (d *Dict[V]) Delete(key string) bool {
	if d == nil {
		return false
	}
	i, ok := d.index[key]
	if !ok {
		return false
	}
	delete(d.index, key)
	last := len(d.entries) - 1
	if i != last {
		d.entries[i] = d.entries[last]
		d.index[d.entries[i].key] = i
	}
	d.entries[last] = entry[V]{}
	d.entries = d.entries[:last]
	if cap(d.entries) > minShrink && len(d.entries) < cap(d.entries)/4 {
		d.shrink()
	}
	return true
}

// shrink rebuilds the table at its current size. Go maps never release their
// buckets, so the index is rebuilt too.
func (d *Dict[V]) shrink() {
	entries := make([]entry[V], len(d.entries), 2*len(d.entries)+1)
	copy(entries, d.entries)
	d.entries = entries
	d.index = make(map[string]int, len(entries))
	for i := range entries {
		d.index[entries[i].key] = i
	}
}

// Random returns a uniformly random entry. The Dict must not be empty.
func (d *Dict[V]) Random() (string, V) {
	return d.At(rand.IntN(len(d.entries)))
}

// At returns the entry at position i, where 0 <= i < Len. A position is only
// meaningful until the next change.
func (d *Dict[V]) At(i int) (string, V) {
	return d.entries[i].key, d.entries[i].value
}

// All iterates over every entry. The Dict must not change meanwhile.
func (d *Dict[V]) All() func(yield func(string, V) bool) {
	return func(yield func(string, V) bool) {
		if d == nil {
			return
		}
		for i := range d.entries {
			if !yield(d.entries[i].key, d.entries[i].value) {
				return
			}
		}
	}
}

// Keys returns every key.
func (d *Dict[V]) Keys() []string {
	keys := make([]string, 0, d.Len())
	for key := range d.All() {
		keys = append(keys, key)
	}
	return keys
}

// Scan visits up to count entries and returns the cursor to continue from. A
// scan starts with cursor 0 and is complete when Scan returns 0.
//
// An entry that is present for the whole scan is visited at least once, even
// if others are added and deleted between calls. Scan walks down from the end
// of the slice, and the cursor is the number of positions left to visit.
// Entries are added at the end, which the scan has passed. A deletion moves
// the last entry to a lower position, so an entry can move from the visited
// part to the unvisited one and be seen twice, but never the other way around.
func (d *Dict[V]) Scan(cursor uint64, count int, visit func(key string, value V)) uint64 {
	n := uint64(d.Len())
	if cursor == 0 || cursor > n {
		cursor = n
	}
	for ; cursor > 0 && count > 0; count-- {
		cursor--
		visit(d.At(int(cursor)))
	}
	return cursor
}
