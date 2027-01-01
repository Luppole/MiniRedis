package server

var listCommands = []command{
	{"lpush", -3, write, pushCommand(true, false)},
	{"rpush", -3, write, pushCommand(false, false)},
	{"lpushx", -3, write, pushCommand(true, true)},
	{"rpushx", -3, write, pushCommand(false, true)},
	{"llen", 2, 0, llen},
	{"lrange", 4, 0, lrange},
}

func push(l *list, value string, front bool) {
	if front {
		l.PushFront(value)
	} else {
		l.PushBack(value)
	}
}

// pushTo adds elements to a list, which it creates if l is nil.
func (s *Server) pushTo(key string, l *list, front bool, values ...string) int {
	if l == nil {
		l = new(list)
		s.db.set(key, l)
	}
	for _, value := range values {
		push(l, value, front)
	}
	s.touch(key)
	return l.Len()
}

func pushCommand(front, onlyExisting bool) func(*conn, []string) {
	return func(c *conn, args []string) {
		l, ok := lookup[*list](c, args[1])
		if !ok {
			return
		}
		if l == nil && onlyExisting {
			c.w.Int(0)
			return
		}
		c.w.Int(int64(c.srv.pushTo(args[1], l, front, args[2:]...)))
	}
}

func llen(c *conn, args []string) {
	if l, ok := lookup[*list](c, args[1]); ok {
		c.w.Int(int64(l.Len()))
	}
}

// rangeArgs parses a start and a stop.
func rangeArgs(c *conn, args []string) (start, stop int64, ok bool) {
	if start, ok = intArg(c, args[0]); ok {
		stop, ok = intArg(c, args[1])
	}
	return start, stop, ok
}

func lrange(c *conn, args []string) {
	start, stop, ok := rangeArgs(c, args[2:])
	if !ok {
		return
	}
	l, ok := lookup[*list](c, args[1])
	if !ok {
		return
	}
	from, to := span(start, stop, l.Len())
	c.w.Array(to - from)
	for i := from; i < to; i++ {
		c.w.Bulk(l.At(i))
	}
}
