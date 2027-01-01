package server

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/Luppole/MiniRedis/internal/resp"
)

func TestPipeline(t *testing.T) {
	c := connect(t)
	var batch []byte
	for i := range 10_000 {
		batch = resp.AppendCommand(batch, "ECHO", strconv.Itoa(i))
	}
	go func() { _, _ = c.conn.Write(batch) }()
	for i := range 10_000 {
		if got := c.receive(); got != strconv.Itoa(i) {
			t.Fatalf("reply %d is %v", i, got)
		}
	}
}

func TestInlineCommands(t *testing.T) {
	c := connect(t)
	if _, err := c.conn.Write([]byte("ECHO \"b c\"\r\nPING\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := c.receive(); got != "b c" {
		t.Errorf("ECHO: %v", got)
	}
	if got := c.receive(); got != "PONG" {
		t.Errorf("PING: %v", got)
	}
}

func TestProtocolError(t *testing.T) {
	c := connect(t)
	if _, err := c.conn.Write([]byte("*1\r\n$x\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := c.receive(); got != replyError("ERR Protocol error: invalid bulk length") {
		t.Errorf("got %v", got)
	}
	c.expectClosed()
}

func TestUnknownCommand(t *testing.T) {
	c := connect(t)
	c.expectError("NOPE a b", "ERR unknown command 'NOPE', with args beginning with: 'a' 'b'")
	c.expectError("ECHO", "ERR wrong number of arguments for 'echo' command")
	if got := c.do("no\r\n+OK"); got != replyError("ERR unknown command 'no  +OK', with args beginning with: ") {
		t.Errorf("a newline got into the error: %q", got)
	}
	c.expect("PING", "PONG")
}

func TestConnectionCommands(t *testing.T) {
	c := connect(t)
	c.expect("ping", "PONG")
	c.expect("PING hi", "hi")
	c.expect("ECHO hi", "hi")
	c.expect("SELECT 0", "OK")
	c.expectError("SELECT 1", "ERR DB index")
	c.expect("CLIENT GETNAME", nil)
	c.expect("CLIENT SETNAME me", "OK")
	c.expect("CLIENT GETNAME", "me")
	if list, _ := c.do("CLIENT", "LIST").(string); !strings.Contains(list, "name=me") {
		t.Errorf("CLIENT LIST: %q", list)
	}
	c.expect("RESET", "RESET")
	c.expect("CLIENT GETNAME", nil)
	c.expect("QUIT", "OK")
	c.expectClosed()
}

func TestHello(t *testing.T) {
	c := connect(t)
	c.expectError("HELLO 4", "NOPROTO")
	hello, ok := c.do("HELLO", "3", "SETNAME", "me").(map[string]any)
	if !ok || hello["proto"] != 3 {
		t.Fatalf("HELLO: %v", hello)
	}
	c.expect("CLIENT GETNAME", "me")
}

func TestPassword(t *testing.T) {
	_, addr := start(t, Config{Password: "secret"})
	c := dial(t, addr)
	c.expectError("PING", "NOAUTH")
	c.expectError("NOPE", "NOAUTH")
	c.expectError("HELLO 3", "NOAUTH")
	c.expectError("AUTH wrong", "WRONGPASS")
	c.expectError("AUTH other secret", "WRONGPASS")
	c.expect("AUTH secret", "OK")
	c.expect("PING", "PONG")
	c.expect("RESET", "RESET")
	c.expectError("PING", "NOAUTH")
	c.expect("AUTH default secret", "OK")

	if _, ok := dial(t, addr).do("HELLO", "3", "AUTH", "default", "secret").(map[string]any); !ok {
		t.Error("cannot log in with HELLO")
	}

	// Before logging in, only small commands are accepted.
	stranger := dial(t, addr)
	stranger.send("ECHO", strings.Repeat("x", 20_000))
	if got := stranger.receive(); got != replyError("ERR Protocol error: invalid bulk length") {
		t.Errorf("got %v", got)
	}
}

func TestMaxClients(t *testing.T) {
	_, addr := start(t, Config{MaxClients: 1})
	first := dial(t, addr)
	first.expect("PING", "PONG")
	second := dial(t, addr)
	if got := second.receive(); got != replyError("ERR max number of clients reached") {
		t.Errorf("got %v", got)
	}
	second.expectClosed()
}

func TestClose(t *testing.T) {
	s, addr := start(t, Config{})
	idle, blocked, sub := dial(t, addr), dial(t, addr), dial(t, addr)
	idle.expect("PING", "PONG")
	blocked.send("BLPOP", "a", "0")
	sub.expect("SUBSCRIBE a", array("subscribe", "a", 1))
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	for _, c := range []*testClient{idle, blocked, sub} {
		c.expectClosed()
	}
	if _, err := net.Dial("tcp", addr); err == nil {
		t.Error("the port is still open")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Serve(listener); err != nil {
		t.Errorf("Serve after Close: %v", err)
	}
}
