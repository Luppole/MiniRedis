package server

var transactionCommands = []command{
	{"multi", 1, controlsMulti, multi},
	{"exec", 1, controlsMulti, execute},
	{"discard", 1, controlsMulti, discard},
	{"watch", -2, controlsMulti, watch},
	{"unwatch", 1, 0, unwatch},
}

// multiState is the transaction of a client.
type multiState struct {
	active  bool
	queue   []queuedCommand
	broken  bool // a command could not be queued
	watched map[string]struct{}
	// conflict is set when somebody changes a watched key.
	conflict bool
}

type queuedCommand struct {
	cmd  *command
	args []string
}

// length returns the number of queued commands, or -1 outside a transaction.
func (m *multiState) length() int {
	if !m.active {
		return -1
	}
	return len(m.queue)
}

func multi(c *conn, _ []string) {
	if c.multi.active {
		c.w.Error("ERR MULTI calls can not be nested")
		return
	}
	c.multi.active = true
	c.multi.broken = false
	c.w.Simple("OK")
}

// execute runs the queue. The lock of the server is held from the first command to
// the last, so no other client can see or change anything in between.
func execute(c *conn, _ []string) {
	s := c.srv
	if !c.multi.active {
		c.w.Error("ERR EXEC without MULTI")
		return
	}
	// A watched key that expired but has not been removed yet is a conflict too.
	for key := range c.multi.watched {
		s.db.get(key)
	}
	queue, broken, conflict := c.multi.queue, c.multi.broken, c.multi.conflict
	s.unwatch(c)
	c.multi = multiState{}
	if broken {
		c.w.Error("EXECABORT Transaction discarded because of previous errors.")
		return
	}
	if conflict {
		c.w.NullArray()
		return
	}

	s.inExec, s.multiLogged = true, false
	c.w.Array(len(queue))
	for _, queued := range queue {
		s.call(c, queued.cmd, queued.args)
	}
	if s.multiLogged {
		s.logCommand("EXEC")
	}
	s.inExec = false
	// Everything is logged already, and EXEC itself must not be.
	s.changed, s.propagate = false, nil
}

func discard(c *conn, _ []string) {
	if !c.multi.active {
		c.w.Error("ERR DISCARD without MULTI")
		return
	}
	c.srv.unwatch(c)
	c.multi = multiState{}
	c.w.Simple("OK")
}

func watch(c *conn, args []string) {
	if c.multi.active {
		c.w.Error("ERR WATCH inside MULTI is not allowed")
		return
	}
	s := c.srv
	if c.multi.watched == nil {
		c.multi.watched = make(map[string]struct{})
	}
	for _, key := range args[1:] {
		s.db.get(key) // remove it now if it has expired
		c.multi.watched[key] = struct{}{}
		if s.watchers[key] == nil {
			s.watchers[key] = make(map[*conn]struct{})
		}
		s.watchers[key][c] = struct{}{}
	}
	c.w.Simple("OK")
}

func unwatch(c *conn, _ []string) {
	c.srv.unwatch(c)
	c.w.Simple("OK")
}

func (s *Server) unwatch(c *conn) {
	for key := range c.multi.watched {
		delete(s.watchers[key], c)
		if len(s.watchers[key]) == 0 {
			delete(s.watchers, key)
		}
	}
	c.multi.watched = nil
	c.multi.conflict = false
}
