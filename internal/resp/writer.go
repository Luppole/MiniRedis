package resp

import (
	"math"
	"strconv"
)

// Writer encodes replies into a buffer. Its zero value writes RESP2.
type Writer struct {
	// RESP3 selects version 3 of the protocol, which adds types such as maps
	// and doubles. In version 2 they are sent as arrays and strings.
	RESP3 bool

	buf []byte
}

// Bytes returns what has been written since the last Reset.
func (w *Writer) Bytes() []byte { return w.buf }

// Reset empties the buffer. A very large buffer is released, so that one big
// reply does not hold on to its memory.
func (w *Writer) Reset() {
	if cap(w.buf) > 1<<20 {
		w.buf = nil
		return
	}
	w.buf = w.buf[:0]
}

func (w *Writer) header(kind byte, n int64) {
	w.buf = append(w.buf, kind)
	w.buf = strconv.AppendInt(w.buf, n, 10)
	w.buf = append(w.buf, '\r', '\n')
}

func (w *Writer) line(kind byte, s string) {
	w.buf = append(w.buf, kind)
	w.buf = append(w.buf, s...)
	w.buf = append(w.buf, '\r', '\n')
}

// Simple writes a short status such as OK. It must not contain a newline.
func (w *Writer) Simple(s string) { w.line('+', s) }

// Error writes an error, which by convention starts with an uppercase code.
func (w *Writer) Error(s string) { w.line('-', s) }

// Int writes an integer.
func (w *Writer) Int(n int64) { w.header(':', n) }

// Bool writes 1 or 0, the way Redis commands answer yes or no.
func (w *Writer) Bool(b bool) {
	if b {
		w.Int(1)
	} else {
		w.Int(0)
	}
}

// Bulk writes a binary-safe string.
func (w *Writer) Bulk(s string) {
	w.header('$', int64(len(s)))
	w.buf = append(w.buf, s...)
	w.buf = append(w.buf, '\r', '\n')
}

// Bulks writes an array of strings.
func (w *Writer) Bulks(items []string) {
	w.Array(len(items))
	for _, s := range items {
		w.Bulk(s)
	}
}

// Null writes a missing value.
func (w *Writer) Null() {
	if w.RESP3 {
		w.buf = append(w.buf, "_\r\n"...)
	} else {
		w.buf = append(w.buf, "$-1\r\n"...)
	}
}

// NullArray writes a missing array, which version 2 tells apart from Null.
func (w *Writer) NullArray() {
	if w.RESP3 {
		w.Null()
	} else {
		w.buf = append(w.buf, "*-1\r\n"...)
	}
}

// Array starts an array. The caller writes the n elements that follow.
func (w *Writer) Array(n int) { w.header('*', int64(n)) }

// Map starts a map. The caller writes n keys, each followed by its value.
func (w *Writer) Map(n int) {
	if w.RESP3 {
		w.header('%', int64(n))
	} else {
		w.Array(2 * n)
	}
}

// Set starts an unordered collection of n elements.
func (w *Writer) Set(n int) {
	if w.RESP3 {
		w.header('~', int64(n))
	} else {
		w.Array(n)
	}
}

// Push starts an out-of-band message, such as one from a pub/sub channel.
func (w *Writer) Push(n int) {
	if w.RESP3 {
		w.header('>', int64(n))
	} else {
		w.Array(n)
	}
}

// Double writes a floating point number.
func (w *Writer) Double(f float64) {
	if w.RESP3 {
		w.line(',', FormatFloat(f))
	} else {
		w.Bulk(FormatFloat(f))
	}
}

// FormatFloat returns the shortest text that parses back to f.
func FormatFloat(f float64) string {
	switch {
	case f == 0:
		return "0" // also for negative zero
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	if abs := math.Abs(f); abs < 1e-6 || abs >= 1e21 {
		return strconv.FormatFloat(f, 'e', -1, 64)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// AppendCommand appends a command in the form that Reader parses.
func AppendCommand(dst []byte, args ...string) []byte {
	w := Writer{buf: dst}
	w.Bulks(args)
	return w.buf
}
