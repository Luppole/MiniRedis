package server

import (
	"math"
	"strconv"

	"github.com/Luppole/MiniRedis/internal/dict"
	"github.com/Luppole/MiniRedis/internal/glob"
)

var hashCommands = []command{
	{"hset", -4, write, hset},
	{"hmset", -4, write, hset},
	{"hsetnx", 4, write, hsetNX},
	{"hget", 3, 0, hget},
	{"hmget", -3, 0, hmget},
	{"hgetall", 2, 0, hgetall},
	{"hkeys", 2, 0, hkeys},
	{"hvals", 2, 0, hvals},
	{"hlen", 2, 0, hlen},
	{"hexists", 3, 0, hexists},
	{"hstrlen", 3, 0, hstrlen},
	{"hdel", -3, write, hdel},
	{"hincrby", 4, write, hincrBy},
	{"hincrbyfloat", 4, write, hincrByFloat},
	{"hscan", -3, 0, hscan},
}

// hashFor returns the hash at a key and creates it if necessary. The caller
// must add a field, because a hash cannot stay empty.
func hashFor(c *conn, key string) (*hash, bool) {
	h, ok := lookup[*hash](c, key)
	if ok && h == nil {
		h = dict.New[string]()
		c.srv.db.set(key, h)
	}
	return h, ok
}

func hset(c *conn, args []string) {
	old := args[0][1] == 'm' || args[0][1] == 'M' // HMSET
	if len(args)%2 != 0 {
		name := "hset"
		if old {
			name = "hmset"
		}
		c.w.Error("ERR wrong number of arguments for '" + name + "' command")
		return
	}
	h, ok := hashFor(c, args[1])
	if !ok {
		return
	}
	added := int64(0)
	for i := 2; i < len(args); i += 2 {
		if h.Set(args[i], args[i+1]) {
			added++
		}
	}
	c.srv.touch(args[1])
	if old {
		c.w.Simple("OK")
	} else {
		c.w.Int(added)
	}
}

func hsetNX(c *conn, args []string) {
	h, ok := lookup[*hash](c, args[1])
	if !ok {
		return
	}
	if h.Has(args[2]) {
		c.w.Int(0)
		return
	}
	h, _ = hashFor(c, args[1])
	h.Set(args[2], args[3])
	c.srv.touch(args[1])
	c.w.Int(1)
}

func hget(c *conn, args []string) {
	if h, ok := lookup[*hash](c, args[1]); ok {
		value, exists := h.Get(args[2])
		replyString(c, value, exists)
	}
}

func hmget(c *conn, args []string) {
	h, ok := lookup[*hash](c, args[1])
	if !ok {
		return
	}
	c.w.Array(len(args) - 2)
	for _, field := range args[2:] {
		value, exists := h.Get(field)
		replyString(c, value, exists)
	}
}

func hgetall(c *conn, args []string) {
	h, ok := lookup[*hash](c, args[1])
	if !ok {
		return
	}
	c.w.Map(h.Len())
	for field, value := range h.All() {
		c.w.Bulk(field)
		c.w.Bulk(value)
	}
}

func hkeys(c *conn, args []string) {
	if h, ok := lookup[*hash](c, args[1]); ok {
		c.w.Bulks(h.Keys())
	}
}

func hvals(c *conn, args []string) {
	h, ok := lookup[*hash](c, args[1])
	if !ok {
		return
	}
	c.w.Array(h.Len())
	for _, value := range h.All() {
		c.w.Bulk(value)
	}
}

func hlen(c *conn, args []string) {
	if h, ok := lookup[*hash](c, args[1]); ok {
		c.w.Int(int64(h.Len()))
	}
}

func hexists(c *conn, args []string) {
	if h, ok := lookup[*hash](c, args[1]); ok {
		c.w.Bool(h.Has(args[2]))
	}
}

func hstrlen(c *conn, args []string) {
	if h, ok := lookup[*hash](c, args[1]); ok {
		value, _ := h.Get(args[2])
		c.w.Int(int64(len(value)))
	}
}

func hdel(c *conn, args []string) {
	h, ok := lookup[*hash](c, args[1])
	if !ok {
		return
	}
	deleted := int64(0)
	for _, field := range args[2:] {
		if h.Delete(field) {
			deleted++
		}
	}
	if deleted > 0 {
		c.srv.shrunk(args[1], h.Len())
	}
	c.w.Int(deleted)
}

func hincrBy(c *conn, args []string) {
	by, ok := intArg(c, args[3])
	if !ok {
		return
	}
	h, ok := lookup[*hash](c, args[1])
	if !ok {
		return
	}
	n := int64(0)
	if value, exists := h.Get(args[2]); exists {
		if n, ok = parseInt(value); !ok {
			c.w.Error("ERR hash value is not an integer")
			return
		}
	}
	if n, ok = addInt(n, by); !ok {
		c.w.Error(errOverflow)
		return
	}
	h, _ = hashFor(c, args[1])
	h.Set(args[2], strconv.FormatInt(n, 10))
	c.srv.touch(args[1])
	c.w.Int(n)
}

func hincrByFloat(c *conn, args []string) {
	by, ok := floatArg(c, args[3])
	if !ok {
		return
	}
	if math.IsInf(by, 0) {
		c.w.Error("ERR value is NaN or Infinity")
		return
	}
	h, ok := lookup[*hash](c, args[1])
	if !ok {
		return
	}
	f := 0.0
	if value, exists := h.Get(args[2]); exists {
		if f, ok = parseFloat(value); !ok {
			c.w.Error("ERR hash value is not a float")
			return
		}
	}
	f += by
	if math.IsNaN(f) || math.IsInf(f, 0) {
		c.w.Error(errNaN)
		return
	}
	result := strconv.FormatFloat(f, 'f', -1, 64)
	h, _ = hashFor(c, args[1])
	h.Set(args[2], result)
	c.srv.touch(args[1])
	c.srv.logInstead("HSET", args[1], args[2], result)
	c.w.Bulk(result)
}

func hscan(c *conn, args []string) {
	options, ok := parseScan(c, args[2], args[3:])
	if !ok {
		return
	}
	h, ok := lookup[*hash](c, args[1])
	if !ok {
		return
	}
	var items []string
	next := h.Scan(options.cursor, options.count, func(field, value string) {
		if glob.Match(options.pattern, field) {
			items = append(items, field, value)
		}
	})
	replyScan(c, next, items)
}
