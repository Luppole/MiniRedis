package server

import (
	"strings"
	"testing"
	"time"
)

func TestExpiry(t *testing.T) {
	c := connect(t)
	c.expect("SET a 1 PX 30", "OK")
	c.expect("SET b 1 EX 100", "OK")
	c.expect("TTL b", 100)
	c.expect("GET a", "1")
	time.Sleep(50 * time.Millisecond)
	c.expect("GET a", nil)
	c.expect("KEYS *", array("b"))
	c.expect("SET b 2", "OK")
	c.expect("TTL b", -1)
	c.expect("EXPIRE b -1", 1)
	c.expect("EXISTS b", 0)
	c.expectError("SET a 1 EX 9223372036854775807", "ERR invalid expire time in 'set' command")
	c.expectError("SET a 1 EX 1 PX 1", "ERR syntax error")
}

// Keys must disappear even if nobody asks for them.
func TestActiveExpiry(t *testing.T) {
	s, addr := start(t, Config{})
	c := dial(t, addr)
	c.expect("SET stays 1", "OK")
	for i := range 1000 {
		c.do("SET", "k"+string(rune('a'+i%26))+strings.Repeat("x", i/26), "v", "PX", "1")
	}
	eventually(t, "all keys expired", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.db.values.Len() == 1
	})
}

func TestScan(t *testing.T) {
	c := connect(t)
	for i := range 100 {
		c.do("SET", "s"+strings.Repeat("x", i), "1")
	}
	collect := func(args ...string) map[string]bool {
		found := make(map[string]bool)
		cursor := "0"
		for {
			reply := c.do(append([]string{"SCAN", cursor}, args...)...).([]any)
			for _, key := range reply[1].([]any) {
				found[key.(string)] = true
			}
			if cursor = reply[0].(string); cursor == "0" {
				return found
			}
		}
	}
	if n := len(collect()); n != 100 {
		t.Errorf("SCAN found %d keys", n)
	}
	if n := len(collect("MATCH", "sx*", "COUNT", "7")); n != 99 {
		t.Errorf("SCAN MATCH found %d keys", n)
	}
	c.expectError("SCAN x", "ERR invalid cursor")
	c.expectError("SCAN 0 COUNT 0", "ERR syntax error")
}
