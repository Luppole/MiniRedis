package resp

import (
	"errors"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func TestReadCommand(t *testing.T) {
	big := strings.Repeat("x", 3*readBufferSize)
	tests := []struct {
		name, input string
		want        []string
	}{
		{"array", "*2\r\n$3\r\nGET\r\n$1\r\na\r\n", []string{"GET", "a"}},
		{"binary", "*1\r\n$4\r\n\r\n\x00\xff\r\n", []string{"\r\n\x00\xff"}},
		{"empty string", "*1\r\n$0\r\n\r\n", []string{""}},
		{"larger than the buffer", "*1\r\n$49152\r\n" + big + "\r\n", []string{big}},
		{"empty array", "*0\r\n", nil},
		{"blank line", "\r\n", nil},
		{"inline", "SET  a b\r\n", []string{"SET", "a", "b"}},
		{"inline with quotes", `SET "a b" 'it\'s' "\n"` + "\n", []string{"SET", "a b", "it's", "\n"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// One byte at a time, to hit every place where input can be cut.
			r := NewReader(iotest.OneByteReader(strings.NewReader(test.input)))
			got, err := r.ReadCommand()
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Errorf("got %q, %v, want %q", got, err, test.want)
			}
			if r.Consumed() != int64(len(test.input)) {
				t.Errorf("consumed %d of %d bytes", r.Consumed(), len(test.input))
			}
			if _, err := r.ReadCommand(); err != io.EOF {
				t.Errorf("got error %v at the end, want EOF", err)
			}
		})
	}
}

func TestReadCommandErrors(t *testing.T) {
	for _, input := range []string{
		"*x\r\n",
		"*99999999\r\n",
		"*1\r\n:1\r\n",
		"*1\r\n\r\n",
		"*1\r\n$-1\r\n",
		"*1\r\n$999999999999\r\n",
		"*1\r\n$1\r\nabc\r\n",
		"SET \"a\r\n",
		strings.Repeat("x", 2*readBufferSize),
	} {
		_, err := NewReader(strings.NewReader(input)).ReadCommand()
		var protocol ProtocolError
		if !errors.As(err, &protocol) {
			t.Errorf("%.30q: got %v, want a ProtocolError", input, err)
		}
	}
}

// A command that is cut off anywhere must not look like a clean end, because
// that is how a damaged log is recognized.
func TestReadCommandCutOff(t *testing.T) {
	const input = "*2\r\n$3\r\nGET\r\n$1\r\na\r\n"
	for n := 1; n < len(input); n++ {
		_, err := NewReader(strings.NewReader(input[:n])).ReadCommand()
		if err != io.ErrUnexpectedEOF {
			t.Errorf("after %d bytes: got %v", n, err)
		}
	}
}

func TestWriter(t *testing.T) {
	tests := []struct {
		name         string
		write        func(w *Writer)
		resp2, resp3 string
	}{
		{"simple", func(w *Writer) { w.Simple("OK") }, "+OK\r\n", "+OK\r\n"},
		{"error", func(w *Writer) { w.Error("ERR no") }, "-ERR no\r\n", "-ERR no\r\n"},
		{"bool", func(w *Writer) { w.Bool(true); w.Bool(false) }, ":1\r\n:0\r\n", ":1\r\n:0\r\n"},
		{"bulks", func(w *Writer) { w.Bulks([]string{"a", ""}) }, "*2\r\n$1\r\na\r\n$0\r\n\r\n", "*2\r\n$1\r\na\r\n$0\r\n\r\n"},
		{"null", (*Writer).Null, "$-1\r\n", "_\r\n"},
		{"null array", (*Writer).NullArray, "*-1\r\n", "_\r\n"},
		{"map", func(w *Writer) { w.Map(2) }, "*4\r\n", "%2\r\n"},
		{"set", func(w *Writer) { w.Set(2) }, "*2\r\n", "~2\r\n"},
		{"push", func(w *Writer) { w.Push(3) }, "*3\r\n", ">3\r\n"},
		{"double", func(w *Writer) { w.Double(1.5) }, "$3\r\n1.5\r\n", ",1.5\r\n"},
	}
	for _, test := range tests {
		for _, resp3 := range []bool{false, true} {
			want := test.resp2
			if resp3 {
				want = test.resp3
			}
			w := Writer{RESP3: resp3}
			test.write(&w)
			if got := string(w.Bytes()); got != want {
				t.Errorf("%s, resp3=%v: got %q, want %q", test.name, resp3, got, want)
			}
		}
	}
}

func TestFormatFloat(t *testing.T) {
	for f, want := range map[float64]string{
		0: "0", 3: "3", -0.5: "-0.5", 0.1: "0.1", 1e20: "100000000000000000000", 1e21: "1e+21", 1e-7: "1e-07",
		math.Inf(1): "inf", math.Inf(-1): "-inf", math.Copysign(0, -1): "0",
	} {
		if got := FormatFloat(f); got != want {
			t.Errorf("FormatFloat(%v) = %q, want %q", f, got, want)
		}
	}
}

// Whatever the input is, the reader must not crash, and what it accepts must
// survive being written and read again.
func FuzzReadCommand(f *testing.F) {
	f.Add("*2\r\n$3\r\nGET\r\n$1\r\na\r\n")
	f.Add("SET \"a b\" 'c'\r\n")
	f.Fuzz(func(t *testing.T, input string) {
		args, err := NewReader(strings.NewReader(input)).ReadCommand()
		if err != nil || len(args) == 0 {
			return
		}
		again, err := NewReader(strings.NewReader(string(AppendCommand(nil, args...)))).ReadCommand()
		if err != nil || !reflect.DeepEqual(args, again) {
			t.Errorf("%q became %q, %v", args, again, err)
		}
	})
}
