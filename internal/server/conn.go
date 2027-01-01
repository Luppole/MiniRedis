package server

import (
	"errors"
	"net"

	"github.com/Luppole/MiniRedis/internal/resp"
)

// conn is a connected client. The fields below mu in Server guard its state
// too, apart from what only its own goroutine uses.
type conn struct {
	srv *Server
	net net.Conn
	id  int64

	r *resp.Reader
	w resp.Writer // the replies to the current batch of commands

	name          string
	authenticated bool
	quit          bool

	multi    multiState
	channels map[string]struct{}
	patterns map[string]struct{}

	waiter *waiter       // set by a blocking command that has to wait
	gone   chan struct{} // closed if the client disconnects while it waits
	peeked chan struct{} // closed when the goroutine from watchForInput ends

	out output
}

func newConn(s *Server, nc net.Conn, id int64) *conn {
	c := &conn{srv: s, net: nc, id: id, r: resp.NewReader(nc), authenticated: s.cfg.Password == ""}
	c.out.net = nc
	if !c.authenticated {
		// Do not let strangers make the server hold large commands.
		c.r.MaxArgs, c.r.MaxBulk = 10, 16*1024
	}
	return c
}

func (c *conn) setAuthenticated() {
	c.authenticated = true
	c.r.MaxArgs, c.r.MaxBulk = resp.DefaultMaxArgs, resp.DefaultMaxBulk
}

// maxBatch is how many commands of a pipeline run without letting other clients
// have a turn.
const maxBatch = 64

// serve runs the client until it disconnects.
func (c *conn) serve() {
	defer c.close()
	var batch [][]string
	for !c.quit {
		var readErr error
		batch, readErr = c.readBatch(batch[:0])
		for todo := batch; len(todo) > 0 && !c.quit; {
			n, waiter := c.runBatch(todo)
			todo = todo[n:]
			if waiter != nil && !c.wait(waiter) {
				return
			}
			if c.flush() != nil {
				return
			}
		}
		var protocol resp.ProtocolError
		if errors.As(readErr, &protocol) && !c.quit {
			c.w.Error("ERR " + protocol.Error())
			_ = c.flush()
		}
		if readErr != nil {
			return
		}
	}
}

// readBatch waits for a command, and then takes the ones that have already
// arrived after it. Running those together is what makes pipelines fast: they
// share one turn at the lock, one write to the log and one reply packet.
func (c *conn) readBatch(batch [][]string) ([][]string, error) {
	if c.peeked != nil {
		<-c.peeked // the reader is free again once there is input
		c.gone, c.peeked = nil, nil
	}
	for {
		args, err := c.r.ReadCommand()
		if err != nil {
			return batch, err
		}
		if len(args) > 0 {
			batch = append(batch, args)
		}
		// Logging in raises the limits on commands, so it has to take effect
		// before the next one is read.
		full := len(batch) == maxBatch || len(batch) > 0 && !c.authenticated
		if full || len(batch) > 0 && !c.r.Buffered() {
			return batch, nil
		}
	}
}

// runBatch runs commands until one of them blocks or ends the connection, or
// until there is a lot to send. It returns how many it ran, and the waiter of
// the one that blocks.
func (c *conn) runBatch(batch [][]string) (int, *waiter) {
	c.srv.mu.Lock()
	defer c.srv.mu.Unlock()
	for i, args := range batch {
		c.srv.dispatch(c, args)
		if c.waiter != nil || c.quit || len(c.w.Bytes()) >= 64*1024 {
			return i + 1, c.waiter
		}
	}
	return len(batch), nil
}

// flush sends the replies, after making sure that the commands they answer are
// in the log.
func (c *conn) flush() error {
	if log := c.srv.aof; log != nil {
		if err := log.Commit(log.Position()); err != nil {
			return err // closing the connection is better than a false OK
		}
	}
	c.out.queue(c.w.Bytes())
	c.w.Reset()
	return c.out.drain()
}

func (c *conn) close() {
	s := c.srv
	s.mu.Lock()
	delete(s.conns, c)
	s.unwatch(c)
	s.unsubscribeAll(c)
	if c.waiter != nil {
		s.stopWaiting(c.waiter)
	}
	s.mu.Unlock()
	c.out.close()
	_ = c.net.Close()
}
