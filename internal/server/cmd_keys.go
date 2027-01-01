package server

import (
	"strings"

	"github.com/Luppole/MiniRedis/internal/deque"
	"github.com/Luppole/MiniRedis/internal/dict"
	"github.com/Luppole/MiniRedis/internal/glob"
)

var keyCommands = []command{
	{"del", -2, write, del},
	{"unlink", -2, write, del},
	{"exists", -2, 0, exists},
	{"touch", -2, 0, exists},
	{"type", 2, 0, func(c *conn, args []string) { c.w.Simple(typeName(c.srv.db.get(args[1]))) }},
	{"keys", 2, 0, keys},
	{"scan", -2, 0, scan},
	{"randomkey", 1, 0, randomKey},
	{"rename", 3, write, rename},
	{"renamenx", 3, write, renameNX},
	{"copy", -3, write, copyKey},
	{"expire", -3, write, expireCommand(1000, false)},
	{"pexpire", -3, write, expireCommand(1, false)},
	{"expireat", -3, write, expireCommand(1000, true)},
	{"pexpireat", -3, write, expireCommand(1, true)},
	{"persist", 2, write, persist},
	{"ttl", 2, 0, ttlCommand(1000, false)},
	{"pttl", 2, 0, ttlCommand(1, false)},
	{"expiretime", 2, 0, ttlCommand(1000, true)},
	{"pexpiretime", 2, 0, ttlCommand(1, true)},
}

func del(c *conn, args []string) {
	deleted := int64(0)
	for _, key := range args[1:] {
		if c.srv.db.get(key) != nil {
			c.srv.db.delete(key)
			c.srv.touch(key)
			deleted++
		}
	}
	c.w.Int(deleted)
}

func exists(c *conn, args []string) {
	found := int64(0)
	for _, key := range args[1:] {
		if c.srv.db.get(key) != nil {
			found++
		}
	}
	c.w.Int(found)
}

func keys(c *conn, args []string) {
	var found []string
	for _, key := range c.srv.db.values.Keys() {
		if glob.Match(args[1], key) && c.srv.db.get(key) != nil {
			found = append(found, key)
		}
	}
	c.w.Bulks(found)
}

func scan(c *conn, args []string) {
	options, ok := parseScan(c, args[1], args[2:])
	if !ok {
		return
	}
	var visited []string
	next := c.srv.db.values.Scan(options.cursor, options.count, func(key string, _ any) {
		visited = append(visited, key)
	})
	// Looking at a key can remove it, so that has to wait until the scan is over.
	var found []string
	for _, key := range visited {
		if !glob.Match(options.pattern, key) {
			continue
		}
		value := c.srv.db.get(key)
		if value != nil && (options.typeName == "" || options.typeName == typeName(value)) {
			found = append(found, key)
		}
	}
	replyScan(c, next, found)
}

func randomKey(c *conn, _ []string) {
	db := c.srv.db
	for db.values.Len() > 0 {
		if key, _ := db.values.Random(); db.get(key) != nil {
			c.w.Bulk(key)
			return
		}
	}
	c.w.Null()
}

func rename(c *conn, args []string) {
	if moveKey(c, args[1], args[2]) {
		c.w.Simple("OK")
	}
}

func renameNX(c *conn, args []string) {
	db := c.srv.db
	if db.get(args[1]) != nil && db.get(args[2]) != nil {
		c.w.Int(0)
	} else if moveKey(c, args[1], args[2]) {
		c.w.Int(1)
	}
}

func moveKey(c *conn, from, to string) bool {
	db := c.srv.db
	value := db.get(from)
	if value == nil {
		c.w.Error(errNoSuchKey)
		return false
	}
	if from == to {
		return true
	}
	at, expires := db.expires.Get(from)
	db.delete(from)
	db.delete(to)
	db.set(to, value)
	if expires {
		db.expires.Set(to, at)
	}
	c.srv.touch(from)
	c.srv.touch(to)
	c.srv.signalList(to)
	return true
}

func copyKey(c *conn, args []string) {
	replace := len(args) == 4 && strings.EqualFold(args[3], "replace")
	if len(args) > 3 && !replace {
		c.w.Error(errSyntax)
		return
	}
	from, to := args[1], args[2]
	if from == to {
		c.w.Error("ERR source and destination objects are the same")
		return
	}
	db := c.srv.db
	value := db.get(from)
	if value == nil || db.get(to) != nil && !replace {
		c.w.Int(0)
		return
	}
	db.delete(to)
	db.set(to, clone(value))
	if at, ok := db.expires.Get(from); ok {
		db.expires.Set(to, at)
	}
	c.srv.touch(to)
	c.srv.signalList(to)
	c.w.Int(1)
}

func clone(value any) any {
	switch v := value.(type) {
	case *list:
		l := new(deque.Deque[string])
		for i := range v.Len() {
			l.PushBack(v.At(i))
		}
		return l
	case *hash:
		return cloneDict(v)
	case *set:
		return cloneDict(v)
	case *zset:
		z := newZset()
		for member, score := range v.scores.All() {
			z.set(member, score)
		}
		return z
	}
	return value // strings cannot be modified
}

func cloneDict[V any](d *dict.Dict[V]) *dict.Dict[V] {
	copied := dict.New[V]()
	for key, value := range d.All() {
		copied.Set(key, value)
	}
	return copied
}

func expireCommand(unit int64, absolute bool) func(*conn, []string) {
	return func(c *conn, args []string) {
		key := args[1]
		n, ok := intArg(c, args[2])
		if !ok {
			return
		}
		var nx, xx, gt, lt bool
		for _, option := range args[3:] {
			switch strings.ToLower(option) {
			case "nx":
				nx = true
			case "xx":
				xx = true
			case "gt":
				gt = true
			case "lt":
				lt = true
			default:
				c.w.Error("ERR Unsupported option " + clean(option))
				return
			}
		}
		if nx && (xx || gt || lt) {
			c.w.Error("ERR NX and XX, GT or LT options at the same time are not compatible")
			return
		}
		if gt && lt {
			c.w.Error("ERR GT and LT options at the same time are not compatible")
			return
		}
		at, ok := c.expiryTime(n, unit, absolute)
		if !ok {
			c.w.Error("ERR invalid expire time in '" + strings.ToLower(args[0]) + "' command")
			return
		}
		if c.srv.db.get(key) == nil {
			c.w.Int(0)
			return
		}
		// A key without an expiry counts as one that expires infinitely late.
		current, has := c.srv.db.expires.Get(key)
		if nx && has || xx && !has || gt && (!has || at <= current) || lt && has && at >= current {
			c.w.Int(0)
			return
		}
		c.srv.setExpiry(key, at)
		c.w.Int(1)
	}
}

func persist(c *conn, args []string) {
	key := args[1]
	removed := c.srv.db.get(key) != nil && c.srv.db.expires.Delete(key)
	if removed {
		c.srv.touch(key)
	}
	c.w.Bool(removed)
}

func ttlCommand(unit int64, absolute bool) func(*conn, []string) {
	return func(c *conn, args []string) {
		if c.srv.db.get(args[1]) == nil {
			c.w.Int(-2)
			return
		}
		at, ok := c.srv.db.expires.Get(args[1])
		switch {
		case !ok:
			c.w.Int(-1)
		case absolute:
			c.w.Int((at + unit/2) / unit)
		default:
			c.w.Int((at - c.srv.db.now + unit/2) / unit)
		}
	}
}
