package server

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTransaction(t *testing.T) {
	c := connect(t)
	c.expect("MULTI", "OK")
	c.expectError("MULTI", "ERR MULTI calls can not be nested")
	c.expect("SET a 1", "QUEUED")
	c.expect("LPUSH a x", "QUEUED")
	c.expect("INCR a", "QUEUED")
	c.expect("EXEC", array("OK", replyError(errWrongType), 2))
	c.expectError("EXEC", "ERR EXEC without MULTI")

	c.expect("MULTI", "OK")
	c.expect("SET a 5", "QUEUED")
	c.expect("DISCARD", "OK")
	c.expect("GET a", "2")

	c.expect("MULTI", "OK")
	c.expect("SET a 5", "QUEUED")
	c.expectError("NOPE", "ERR unknown command")
	c.expectError("EXEC", "EXECABORT")
	c.expect("GET a", "2")
}

func TestWatch(t *testing.T) {
	_, addr := start(t, Config{})
	a, b := dial(t, addr), dial(t, addr)
	attempt := func(interfere, want string) {
		t.Helper()
		a.expect("MSET k 1 other 1", "OK")
		a.expect("WATCH k missing", "OK")
		b.do(strings.Fields(interfere)...)
		a.expect("MULTI", "OK")
		a.expect("SET result done", "QUEUED")
		if want == "conflict" {
			a.expect("EXEC", nil)
		} else {
			a.expect("EXEC", array("OK"))
		}
		b.expect("FLUSHALL", "OK")
	}
	attempt("PING", "success")
	attempt("SET other 2", "success")
	attempt("GET k", "success")
	attempt("SET k 2", "conflict")
	attempt("DEL k", "conflict")
	attempt("SET missing 1", "conflict")
	attempt("RENAME other k", "conflict")
	attempt("EXPIRE k 100", "conflict")
	attempt("FLUSHALL", "conflict")

	a.expect("SET k 1 PX 20", "OK")
	a.expect("WATCH k", "OK")
	time.Sleep(40 * time.Millisecond)
	a.expect("MULTI", "OK")
	a.expect("PING", "QUEUED")
	a.expect("EXEC", nil)

	a.expect("WATCH k", "OK")
	b.expect("SET k 2", "OK")
	a.expect("UNWATCH", "OK")
	a.expect("MULTI", "OK")
	a.expect("EXEC", array())
}

// TestAtomicity moves money between accounts from many clients. The total must
// look right to everyone at every moment.
func TestAtomicity(t *testing.T) {
	_, addr := start(t, Config{})
	dial(t, addr).expect("MSET from 1000 to 0", "OK")
	var wg sync.WaitGroup
	for range 8 {
		c := dial(t, addr)
		wg.Go(func() {
			for range 100 {
				c.do("MULTI")
				c.do("DECR", "from")
				c.do("INCR", "to")
				c.do("EXEC")
				values := c.do("MGET", "from", "to").([]any)
				from, _ := parseInt(values[0].(string))
				to, _ := parseInt(values[1].(string))
				if from+to != 1000 {
					t.Errorf("the total is %d", from+to)
				}
			}
		})
	}
	wg.Wait()
	dial(t, addr).expect("MGET from to", array("200", "800"))
}
