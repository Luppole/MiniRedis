package server

import (
	"strings"
	"testing"
)

func TestPubSub(t *testing.T) {
	_, addr := start(t, Config{})
	sub, c := dial(t, addr), dial(t, addr)
	sub.send("SUBSCRIBE", "news", "sport")
	for i, channel := range []string{"news", "sport"} {
		if got, _ := sub.receive().([]any); len(got) != 3 || got[1] != channel || got[2] != i+1 {
			t.Errorf("SUBSCRIBE: %v", got)
		}
	}
	sub.expect("PSUBSCRIBE n*", array("psubscribe", "n*", 3))
	c.expect("PUBSUB NUMSUB news x", array("news", 1, "x", 0))
	c.expect("PUBSUB NUMPAT", 1)
	c.expect("PUBSUB CHANNELS s*", array("sport"))
	c.expect("PUBLISH news hello", 2)
	got := []any{sub.receive(), sub.receive()}
	want := []any{array("message", "news", "hello"), array("pmessage", "n*", "news", "hello")}
	for i := range want {
		if !equal(got[i], want[i]) {
			t.Errorf("message %d is %v, want %v", i, got[i], want[i])
		}
	}
	sub.expectError("GET a", "ERR Can't execute 'get'")
	sub.expect("PING", array("pong", ""))
	sub.expect("UNSUBSCRIBE news", array("unsubscribe", "news", 2))
	sub.expect("PUNSUBSCRIBE", array("punsubscribe", "n*", 1))
	sub.expect("UNSUBSCRIBE", array("unsubscribe", "sport", 0))
	sub.expect("UNSUBSCRIBE", array("unsubscribe", nil, 0))
	sub.expect("GET a", nil)
	c.expect("PUBLISH news hello", 0)

	// Version 3 marks messages, so other commands can be used meanwhile.
	sub.do("HELLO", "3")
	sub.expect("SUBSCRIBE news", pushed{"subscribe", "news", 1})
	sub.expect("GET a", nil)
	sub.expect("PUBLISH news hi", pushed{"message", "news", "hi"})
	if got := sub.receive(); got != 1 {
		t.Errorf("PUBLISH: %v", got)
	}
	_ = sub.conn.Close()
	eventually(t, "the subscription is gone", func() bool { return c.do("PUBLISH", "news", "x") == 0 })
}

// A subscriber that does not read must be disconnected, and must not hold up
// the publisher.
func TestSlowSubscriber(t *testing.T) {
	_, addr := start(t, Config{})
	sub, c := dial(t, addr), dial(t, addr)
	sub.expect("SUBSCRIBE news", array("subscribe", "news", 1))
	message := strings.Repeat("x", 1<<20)
	for range 200 {
		if c.do("PUBLISH", "news", message) == 0 {
			return
		}
	}
	t.Error("the subscriber is still connected after 200 MB")
}
