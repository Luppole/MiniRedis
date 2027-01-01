// Package deque provides a double-ended queue backed by a ring buffer.
package deque

const minCapacity = 8

// Deque is a list with fast access to both ends and to any position. The zero
// value is empty, and the read methods also accept a nil *Deque.
type Deque[T any] struct {
	buf  []T // the length is zero or a power of two
	head int
	n    int
}

// Len returns the number of elements.
func (d *Deque[T]) Len() int {
	if d == nil {
		return 0
	}
	return d.n
}

func (d *Deque[T]) slot(i int) *T { return &d.buf[(d.head+i)&(len(d.buf)-1)] }

// At returns element i, where 0 <= i < Len.
func (d *Deque[T]) At(i int) T { return *d.slot(i) }

// Set replaces element i, where 0 <= i < Len.
func (d *Deque[T]) Set(i int, v T) { *d.slot(i) = v }

// PushFront adds an element before the first one.
func (d *Deque[T]) PushFront(v T) {
	d.grow()
	d.head = (d.head - 1) & (len(d.buf) - 1)
	d.n++
	d.Set(0, v)
}

// PushBack adds an element after the last one.
func (d *Deque[T]) PushBack(v T) {
	d.grow()
	d.n++
	d.Set(d.n-1, v)
}

// PopFront removes the first element. The Deque must not be empty.
func (d *Deque[T]) PopFront() T {
	var zero T
	v := d.At(0)
	d.Set(0, zero)
	d.head = (d.head + 1) & (len(d.buf) - 1)
	d.n--
	d.shrink()
	return v
}

// PopBack removes the last element. The Deque must not be empty.
func (d *Deque[T]) PopBack() T {
	var zero T
	v := d.At(d.n - 1)
	d.Set(d.n-1, zero)
	d.n--
	d.shrink()
	return v
}

// Insert places v before element i, where 0 <= i <= Len.
func (d *Deque[T]) Insert(i int, v T) {
	d.PushBack(v)
	for j := d.n - 1; j > i; j-- {
		d.Set(j, d.At(j-1))
	}
	d.Set(i, v)
}

// Filter keeps the elements for which keep returns true, in order.
func (d *Deque[T]) Filter(keep func(T) bool) {
	n := d.n
	kept := 0
	for i := range n {
		if v := d.At(i); keep(v) {
			d.Set(kept, v)
			kept++
		}
	}
	for d.n > kept {
		d.PopBack()
	}
}

func (d *Deque[T]) grow() {
	if d.n == len(d.buf) {
		d.resize(max(minCapacity, 2*len(d.buf)))
	}
}

func (d *Deque[T]) shrink() {
	if len(d.buf) > minCapacity && d.n <= len(d.buf)/4 {
		d.resize(len(d.buf) / 2)
	}
}

func (d *Deque[T]) resize(capacity int) {
	buf := make([]T, capacity)
	for i := range d.n {
		buf[i] = d.At(i)
	}
	d.buf, d.head = buf, 0
}
