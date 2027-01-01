package server

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Luppole/MiniRedis/internal/resp"
)

// replyError is an error that the server sent, as opposed to a broken
// connection.
type replyError string

// pushed is a RESP3 out-of-band message.
type pushed []any

// testClient is a minimal client. It returns replies as string, int, nil,
// float64, []any, map[string]any, pushed or replyError.
type testClient struct {
	t    testing.TB
	conn net.Conn
	r    *bufio.Reader
}

func dial(t testing.TB, addr string) *testClient {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &testClient{t, conn, bufio.NewReader(conn)}
}

func (c *testClient) send(args ...string) {
	c.t.Helper()
	if _, err := c.conn.Write(resp.AppendCommand(nil, args...)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testClient) receive() any {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reply, err := readReply(c.r)
	if err != nil {
		c.t.Fatalf("no reply: %v", err)
	}
	return reply
}

func (c *testClient) do(args ...string) any {
	c.t.Helper()
	c.send(args...)
	return c.receive()
}

// expect runs a command, written with spaces between the arguments.
func (c *testClient) expect(command string, want any) {
	c.t.Helper()
	if got := c.do(strings.Fields(command)...); !equal(got, want) {
		c.t.Errorf("%s\n got %#v\nwant %#v", command, got, want)
	}
}

// expectError runs a command that must fail with the given code or message.
func (c *testClient) expectError(command, prefix string) {
	c.t.Helper()
	got, ok := c.do(strings.Fields(command)...).(replyError)
	if !ok || !strings.HasPrefix(string(got), prefix) {
		c.t.Errorf("%s: got %q, want an error starting with %q", command, got, prefix)
	}
}

// expectClosed checks that the server hangs up.
func (c *testClient) expectClosed() {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err := readReply(c.r)
	var timeout net.Error
	if err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		c.t.Errorf("the connection is still open: %v", err)
	}
}

func readReply(r *bufio.Reader) (any, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(line, "\r\n")
	kind, rest := line[0], line[1:]
	switch kind {
	case '+':
		return rest, nil
	case '-':
		return replyError(rest), nil
	case '_':
		return nil, nil
	case ',':
		return strconv.ParseFloat(rest, 64)
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return nil, fmt.Errorf("unexpected reply %q", line)
	}
	switch {
	case kind == ':':
		return n, nil
	case n < 0:
		return nil, nil
	case kind == '$':
		data := make([]byte, n+2)
		_, err := io.ReadFull(r, data)
		return string(data[:n]), err
	case kind == '%':
		m := make(map[string]any, n)
		for range n {
			key, err := readReply(r)
			if err != nil {
				return nil, err
			}
			if m[fmt.Sprint(key)], err = readReply(r); err != nil {
				return nil, err
			}
		}
		return m, nil
	case kind == '*' || kind == '~' || kind == '>':
		items := make([]any, n)
		for i := range items {
			if items[i], err = readReply(r); err != nil {
				return nil, err
			}
		}
		if kind == '>' {
			return pushed(items), nil
		}
		return items, nil
	}
	return nil, fmt.Errorf("unexpected reply %q", line)
}

// start runs a server on a free port until the test ends.
func start(t testing.TB, cfg Config) (*Server, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- s.Serve(listener) }()
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return s, listener.Addr().String()
}

// connect starts a server with an empty database and connects to it.
func connect(t testing.TB) *testClient {
	t.Helper()
	_, addr := start(t, Config{})
	return dial(t, addr)
}

func equal(got, want any) bool { return reflect.DeepEqual(got, want) }

// array makes the expected reply of a command that returns several values.
func array(items ...any) []any {
	if items == nil {
		return []any{}
	}
	return items
}

// eventually waits for a condition that another goroutine brings about.
func eventually(t testing.TB, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting until %s", what)
}
