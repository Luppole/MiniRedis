package server

import (
	"math"
	"time"
)

var blockingCommands = []command{
	{"blpop", -3, write, blockingPop(true)},
	{"brpop", -3, write, blockingPop(false)},
}

// waiter is a client that waits for an element of a list.
type waiter struct {
	conn    *conn
	keys    []string
	front   bool
	timeout time.Duration  // zero to wait forever
	result  chan [2]string // receives the key and the element
}

// wait sleeps until the blocking command of this client can be answered. It
// returns false if the client left meanwhile.
func (c *conn) wait(w *waiter) bool {
	if c.flush() != nil { // earlier commands in the pipeline
		return false
	}
	var timeout <-chan time.Time
	if w.timeout > 0 {
		timer := time.NewTimer(w.timeout)
		defer timer.Stop()
		timeout = timer.C
	}
	c.watchForInput()

	select {
	case result := <-w.result:
		c.replyPopped(result)
		return true
	case <-c.gone:
		return false
	case <-timeout:
	}

	// An element may have been handed over just now.
	c.srv.mu.Lock()
	defer c.srv.mu.Unlock()
	select {
	case result := <-w.result:
		c.replyPopped(result)
	default:
		c.srv.stopWaiting(w)
		c.w.NullArray()
	}
	return true
}

func (c *conn) replyPopped(result [2]string) {
	c.w.Array(2)
	c.w.Bulk(result[0])
	c.w.Bulk(result[1])
}

// watchForInput closes c.gone if the client disconnects. Only a read can notice
// that, and the client may also send its next command, which has to stay in the
// buffer. The goroutine therefore only waits for input, without consuming it.
// It can outlive the blocking command, and then also serves the next one.
func (c *conn) watchForInput() {
	if c.peeked != nil {
		return
	}
	gone, peeked := make(chan struct{}), make(chan struct{})
	c.gone, c.peeked = gone, peeked
	go func() {
		defer close(peeked)
		if c.r.Wait() != nil {
			close(gone)
		}
	}()
}

// blockingPop takes an element from the first list that has one. If all of them
// are empty, the client waits. Only its own goroutine sleeps, in conn.wait.
func blockingPop(front bool) func(*conn, []string) {
	return func(c *conn, args []string) {
		s := c.srv
		seconds, ok := parseFloat(args[len(args)-1])
		if !ok || seconds > math.MaxInt64/float64(time.Second)/2 {
			c.w.Error("ERR timeout is not a float or out of range")
			return
		}
		if seconds < 0 {
			c.w.Error("ERR timeout is negative")
			return
		}
		keys := args[1 : len(args)-1]
		for _, key := range keys {
			l, ok := lookup[*list](c, key)
			if !ok {
				return
			}
			if l != nil {
				c.replyPopped(s.popFor(key, l, front))
				return
			}
		}
		if s.inExec {
			// Waiting would hold up everybody.
			c.w.NullArray()
			return
		}
		// A tiny timeout must not round down to zero, which means forever.
		timeout := time.Duration(math.Ceil(seconds * float64(time.Second)))
		c.waiter = &waiter{conn: c, keys: keys, front: front, timeout: timeout, result: make(chan [2]string, 1)}
		for _, key := range keys {
			s.blocked[key] = append(s.blocked[key], c.waiter)
		}
	}
}

// popFor pops an element for BLPOP or BRPOP, which are logged without the
// blocking.
func (s *Server) popFor(key string, l *list, front bool) [2]string {
	name := "RPOP"
	if front {
		name = "LPOP"
	}
	value := pop(l, front)
	s.shrunk(key, l.Len())
	s.logInstead(name, key)
	return [2]string{key, value}
}

// signalList notes that a list may have elements for clients that wait.
func (s *Server) signalList(key string) {
	if len(s.blocked[key]) > 0 {
		s.ready = append(s.ready, key)
	}
}

// serveBlocked hands out new elements, to the client that has waited longest
// first. It runs after a command or a whole transaction.
func (s *Server) serveBlocked() {
	for len(s.ready) > 0 {
		key := s.ready[0]
		s.ready = s.ready[1:]
		for len(s.blocked[key]) > 0 {
			l, ok := s.db.get(key).(*list)
			if !ok {
				break
			}
			w := s.blocked[key][0]
			s.stopWaiting(w)
			s.propagate = nil
			w.result <- s.popFor(key, l, w.front)
			s.logCommand(s.propagate[0]...)
		}
	}
}

// stopWaiting removes a waiter from the queues of all its keys.
func (s *Server) stopWaiting(w *waiter) {
	w.conn.waiter = nil
	for _, key := range w.keys {
		queue := s.blocked[key]
		kept := queue[:0]
		for _, other := range queue {
			if other != w {
				kept = append(kept, other)
			}
		}
		clear(queue[len(kept):])
		if len(kept) == 0 {
			delete(s.blocked, key)
		} else {
			s.blocked[key] = kept
		}
	}
}

func (s *Server) countBlocked() int {
	n := 0
	for c := range s.conns {
		if c.waiter != nil {
			n++
		}
	}
	return n
}
