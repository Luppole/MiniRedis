package server

import (
	"strings"
	"sync"
	"testing"
)

func TestBlockingPop(t *testing.T) {
	s, addr := start(t, Config{})
	blocked := func(n int) {
		t.Helper()
		eventually(t, "clients are blocked", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.countBlocked() == n
		})
	}
	first, second, c := dial(t, addr), dial(t, addr), dial(t, addr)

	c.expect("RPUSH b 1 2", 2)
	first.expect("BLPOP a b 0", array("b", "1"))
	first.expect("BRPOP a b 0", array("b", "2"))
	first.expect("BLPOP a 0.02", nil)
	first.expectError("BLPOP a -1", "ERR timeout is negative")
	first.expectError("BLPOP a x", "ERR timeout is not a float")

	// Whoever has waited longest comes first.
	first.send("BLPOP", "a", "b", "0")
	blocked(1)
	second.send("BLPOP", "b", "0")
	blocked(2)
	c.expect("RPUSH b 1 2 3", 3)
	if got := first.receive(); !equal(got, array("b", "1")) {
		t.Errorf("first got %v", got)
	}
	if got := second.receive(); !equal(got, array("b", "2")) {
		t.Errorf("second got %v", got)
	}
	c.expect("LRANGE b 0 -1", array("3"))

	// Commands sent while blocked run afterwards.
	first.send("BLPOP", "a", "0")
	first.send("PING")
	blocked(1)
	c.expect("LPUSH a x", 1)
	if got := first.receive(); !equal(got, array("a", "x")) {
		t.Errorf("got %v", got)
	}
	if got := first.receive(); got != "PONG" {
		t.Errorf("got %v", got)
	}

	// Several blocking commands can be sent at once.
	first.send("BLPOP", "a", "0")
	first.send("BLPOP", "a", "0.02")
	first.send("BLPOP", "a", "0")
	blocked(1)
	c.expect("LPUSH a x", 1)
	if got := []any{first.receive(), first.receive()}; !equal(got, array(array("a", "x"), nil)) {
		t.Errorf("got %v", got)
	}
	blocked(1)
	c.expect("LPUSH a y", 1)
	if got := first.receive(); !equal(got, array("a", "y")) {
		t.Errorf("got %v", got)
	}

	// A list that is filled and emptied in one transaction wakes nobody.
	first.send("BLPOP", "a", "0")
	blocked(1)
	c.expect("MULTI", "OK")
	c.expect("LPUSH a x", "QUEUED")
	c.expect("DEL a", "QUEUED")
	c.expect("EXEC", array(1, 1))
	blocked(1)

	// A client that leaves must not take an element with it.
	_ = first.conn.Close()
	blocked(0)
	c.expect("LPUSH a x", 1)
	c.expect("LLEN a", 1)
}

// TestQueue passes elements through a list with many blocked clients, and
// checks that each one arrives exactly once.
func TestQueue(t *testing.T) {
	_, addr := start(t, Config{})
	const workers, jobs = 10, 2000
	var mu sync.Mutex
	done := make(map[any]int)
	var wg sync.WaitGroup
	for range workers {
		c := dial(t, addr)
		wg.Go(func() {
			for {
				job := c.do("BLPOP", "jobs", "0").([]any)[1]
				if job == "stop" {
					return
				}
				mu.Lock()
				done[job]++
				mu.Unlock()
			}
		})
	}
	c := dial(t, addr)
	for i := range jobs {
		c.do("RPUSH", "jobs", strings.Repeat("x", i+1))
	}
	for range workers {
		c.do("RPUSH", "jobs", "stop")
	}
	wg.Wait()
	if len(done) != jobs {
		t.Errorf("%d jobs arrived, want %d", len(done), jobs)
	}
	for _, n := range done {
		if n != 1 {
			t.Errorf("a job arrived %d times", n)
		}
	}
}

func TestNoBlockingInTransaction(t *testing.T) {
	c := connect(t)
	c.expect("MULTI", "OK")
	c.expect("BLPOP missing 0", "QUEUED")
	c.expect("EXEC", array(nil))
}
