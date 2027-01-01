// Package resp implements the Redis serialization protocol, versions 2 and 3.
package resp

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Limits on a single command, matching the defaults of Redis.
const (
	DefaultMaxArgs = 1024 * 1024
	DefaultMaxBulk = 512 * 1024 * 1024
)

const readBufferSize = 16 * 1024

// ProtocolError reports input that is not valid RESP. The stream cannot be
// resynchronized after one, so the connection has to be closed.
type ProtocolError string

func (e ProtocolError) Error() string { return "Protocol error: " + string(e) }

// Reader parses commands from a stream.
type Reader struct {
	// MaxArgs and MaxBulk bound the number of arguments in a command and the
	// size of each one.
	MaxArgs int
	MaxBulk int

	br       *bufio.Reader
	consumed int64
}

// NewReader returns a Reader with the default limits.
func NewReader(r io.Reader) *Reader {
	return &Reader{
		MaxArgs: DefaultMaxArgs,
		MaxBulk: DefaultMaxBulk,
		br:      bufio.NewReaderSize(r, readBufferSize),
	}
}

// Buffered reports whether more input has already been received. A server uses
// it to answer a pipeline of commands with one write.
func (r *Reader) Buffered() bool { return r.br.Buffered() > 0 }

// Consumed returns how many bytes of the stream have been parsed.
func (r *Reader) Consumed() int64 { return r.consumed }

// Wait blocks until there is input to parse or the stream fails.
func (r *Reader) Wait() error {
	_, err := r.br.Peek(1)
	return err
}

// ReadCommand returns the next command and its arguments. The result is empty
// for a blank line or an empty array, which callers should skip.
//
// The error is io.EOF only if the stream ends between two commands. If it ends
// inside one, the error is io.ErrUnexpectedEOF.
func (r *Reader) ReadCommand() ([]string, error) {
	start := r.consumed
	args, err := r.readCommand()
	if errors.Is(err, io.EOF) && (r.consumed > start || r.Buffered()) {
		err = io.ErrUnexpectedEOF
	}
	return args, err
}

func (r *Reader) readCommand() ([]string, error) {
	line, err := r.readLine()
	if err != nil {
		return nil, err
	}
	if len(line) == 0 {
		return nil, nil
	}
	if line[0] != '*' {
		return splitInline(string(line))
	}
	n, err := strconv.Atoi(string(line[1:]))
	if err != nil || n > r.MaxArgs {
		return nil, ProtocolError("invalid multibulk length")
	}
	if n <= 0 {
		return nil, nil
	}
	// The declared length is not trusted for the allocation: a client could
	// announce a million arguments and never send them.
	args := make([]string, 0, min(n, 64))
	for range n {
		arg, err := r.readBulk()
		if err != nil {
			return nil, noEOF(err)
		}
		args = append(args, arg)
	}
	return args, nil
}

func (r *Reader) readBulk() (string, error) {
	line, err := r.readLine()
	if err != nil {
		return "", err
	}
	if len(line) == 0 || line[0] != '$' {
		got := byte(' ')
		if len(line) > 0 {
			got = line[0]
		}
		return "", ProtocolError(fmt.Sprintf("expected '$', got '%c'", got))
	}
	n, err := strconv.Atoi(string(line[1:]))
	if err != nil || n < 0 || n > r.MaxBulk {
		return "", ProtocolError("invalid bulk length")
	}

	size := n + 2
	var data []byte
	if size <= r.br.Size() {
		if data, err = r.br.Peek(size); err != nil {
			return "", err
		}
		defer func() { _, _ = r.br.Discard(size) }()
	} else {
		// Grow with the data that arrives rather than with the length claimed.
		var buf bytes.Buffer
		if _, err := io.CopyN(&buf, r.br, int64(size)); err != nil {
			return "", err
		}
		data = buf.Bytes()
	}
	if data[n] != '\r' || data[n+1] != '\n' {
		return "", ProtocolError("bulk string is not terminated by CRLF")
	}
	r.consumed += int64(size)
	return string(data[:n]), nil
}

// readLine returns the next line without its ending. The slice is valid until
// the next read.
func (r *Reader) readLine() ([]byte, error) {
	line, err := r.br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return nil, ProtocolError("too big inline request")
	}
	if err != nil {
		if len(line) > 0 {
			err = noEOF(err)
		}
		return nil, err
	}
	r.consumed += int64(len(line))
	line = line[:len(line)-1]
	return bytes.TrimSuffix(line, []byte{'\r'}), nil
}

func noEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// splitInline parses a command typed by hand, for example over telnet.
// Arguments are separated by spaces and can be quoted.
func splitInline(line string) ([]string, error) {
	var args []string
	for {
		line = strings.TrimLeft(line, " \t")
		if line == "" {
			return args, nil
		}
		var arg strings.Builder
		i := 0
		for i < len(line) && line[i] != ' ' && line[i] != '\t' {
			quote := line[i]
			if quote != '"' && quote != '\'' {
				arg.WriteByte(line[i])
				i++
				continue
			}
			i++
			for i < len(line) && line[i] != quote {
				if line[i] == '\\' && i+1 < len(line) {
					i++
					arg.WriteByte(unescape(line[i], quote))
				} else {
					arg.WriteByte(line[i])
				}
				i++
			}
			if i == len(line) {
				return nil, ProtocolError("unbalanced quotes in request")
			}
			i++
		}
		args = append(args, arg.String())
		line = line[i:]
	}
}

func unescape(c, quote byte) byte {
	if quote == '"' {
		switch c {
		case 'n':
			return '\n'
		case 'r':
			return '\r'
		case 't':
			return '\t'
		}
	}
	return c
}
