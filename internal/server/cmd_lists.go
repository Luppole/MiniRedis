package server

import "strings"

var listCommands = []command{
	{"lpush", -3, write, pushCommand(true, false)},
	{"rpush", -3, write, pushCommand(false, false)},
	{"lpushx", -3, write, pushCommand(true, true)},
	{"rpushx", -3, write, pushCommand(false, true)},
	{"lpop", -2, write, popCommand(true)},
	{"rpop", -2, write, popCommand(false)},
	{"llen", 2, 0, llen},
	{"lrange", 4, 0, lrange},
	{"lindex", 3, 0, lindex},
	{"lset", 4, write, lset},
	{"linsert", 5, write, linsert},
	{"lrem", 4, write, lrem},
	{"ltrim", 4, write, ltrim},
	{"lmove", 5, write, lmove},
	{"rpoplpush", 3, write, func(c *conn, args []string) { moveElement(c, args[1], args[2], false, true) }},
}

func push(l *list, value string, front bool) {
	if front {
		l.PushFront(value)
	} else {
		l.PushBack(value)
	}
}

func pop(l *list, front bool) string {
	if front {
		return l.PopFront()
	}
	return l.PopBack()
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
	s.signalList(key)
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

func popCommand(front bool) func(*conn, []string) {
	return func(c *conn, args []string) {
		if len(args) > 3 {
			c.w.Error("ERR wrong number of arguments for '" + strings.ToLower(args[0]) + "' command")
			return
		}
		count, many := int64(1), len(args) == 3
		if many {
			var ok bool
			if count, ok = parseInt(args[2]); !ok || count < 0 {
				c.w.Error("ERR value is out of range, must be positive")
				return
			}
		}
		l, ok := lookup[*list](c, args[1])
		switch {
		case !ok:
			return
		case l == nil && many:
			c.w.NullArray()
			return
		case l == nil:
			c.w.Null()
			return
		}
		n := int(min(count, int64(l.Len())))
		if many {
			c.w.Array(n)
		}
		for range n {
			c.w.Bulk(pop(l, front))
		}
		if n > 0 {
			c.srv.shrunk(args[1], l.Len())
		}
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

// position converts an index that may be negative, and reports whether it is
// in the list.
func position(l *list, index int64) (int, bool) {
	if index < 0 {
		index += int64(l.Len())
	}
	return int(index), index >= 0 && index < int64(l.Len())
}

func lindex(c *conn, args []string) {
	l, ok := lookup[*list](c, args[1])
	if !ok {
		return
	}
	if l == nil {
		c.w.Null()
		return
	}
	index, ok := intArg(c, args[2])
	if !ok {
		return
	}
	if i, ok := position(l, index); ok {
		c.w.Bulk(l.At(i))
	} else {
		c.w.Null()
	}
}

func lset(c *conn, args []string) {
	l, ok := lookup[*list](c, args[1])
	if !ok {
		return
	}
	if l == nil {
		c.w.Error(errNoSuchKey)
		return
	}
	index, ok := intArg(c, args[2])
	if !ok {
		return
	}
	i, ok := position(l, index)
	if !ok {
		c.w.Error("ERR index out of range")
		return
	}
	l.Set(i, args[3])
	c.srv.touch(args[1])
	c.w.Simple("OK")
}

func linsert(c *conn, args []string) {
	where := strings.ToLower(args[2])
	if where != "before" && where != "after" {
		c.w.Error(errSyntax)
		return
	}
	l, ok := lookup[*list](c, args[1])
	if !ok {
		return
	}
	if l == nil {
		c.w.Int(0)
		return
	}
	for i := range l.Len() {
		if l.At(i) != args[3] {
			continue
		}
		if where == "after" {
			i++
		}
		l.Insert(i, args[4])
		c.srv.touch(args[1])
		c.w.Int(int64(l.Len()))
		return
	}
	c.w.Int(-1)
}

// lrem removes the first count occurrences of a value, the last ones if count
// is negative, or all of them if it is zero.
func lrem(c *conn, args []string) {
	count, ok := intArg(c, args[2])
	if !ok {
		return
	}
	l, ok := lookup[*list](c, args[1])
	if !ok {
		return
	}
	total := int64(0)
	for i := range l.Len() {
		if l.At(i) == args[3] {
			total++
		}
	}
	first, last := int64(0), total // which occurrences to remove
	if count > 0 {
		last = min(count, total)
	} else if count < 0 && count > -total {
		first = total + count
	}
	if first == last {
		c.w.Int(0)
		return
	}
	seen := int64(0)
	l.Filter(func(value string) bool {
		if value != args[3] {
			return true
		}
		seen++
		return seen <= first || seen > last
	})
	c.srv.shrunk(args[1], l.Len())
	c.w.Int(last - first)
}

func ltrim(c *conn, args []string) {
	start, stop, ok := rangeArgs(c, args[2:])
	if !ok {
		return
	}
	l, ok := lookup[*list](c, args[1])
	if !ok {
		return
	}
	if l != nil {
		from, to := span(start, stop, l.Len())
		for range l.Len() - to {
			l.PopBack()
		}
		for range from {
			l.PopFront()
		}
		c.srv.shrunk(args[1], l.Len())
	}
	c.w.Simple("OK")
}

func lmove(c *conn, args []string) {
	from, to := strings.ToLower(args[3]), strings.ToLower(args[4])
	if from != "left" && from != "right" || to != "left" && to != "right" {
		c.w.Error(errSyntax)
		return
	}
	moveElement(c, args[1], args[2], from == "left", to == "left")
}

func moveElement(c *conn, from, to string, popFront, pushFront bool) {
	source, ok := lookup[*list](c, from)
	if !ok {
		return
	}
	if source == nil {
		c.w.Null()
		return
	}
	target, ok := lookup[*list](c, to)
	if !ok {
		return
	}
	value := pop(source, popFront)
	c.srv.pushTo(to, target, pushFront, value)
	c.srv.shrunk(from, source.Len())
	c.w.Bulk(value)
}
