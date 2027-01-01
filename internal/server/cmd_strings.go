package server

import (
	"math"
	"strconv"
	"strings"

	"github.com/Luppole/MiniRedis/internal/resp"
)

var stringCommands = []command{
	{"get", 2, 0, get},
	{"set", -3, write, setString},
	{"setnx", 3, write, setNX},
	{"setex", 4, write, setWithExpiry(1000)},
	{"psetex", 4, write, setWithExpiry(1)},
	{"getset", 3, write, getSet},
	{"getdel", 2, write, getDel},
	{"getex", -2, write, getEx},
	{"mget", -2, 0, mget},
	{"mset", -3, write, mset},
	{"msetnx", -3, write, msetNX},
	{"append", 3, write, appendString},
	{"strlen", 2, 0, strlen},
	{"getrange", 4, 0, getRange},
	{"substr", 4, 0, getRange},
	{"setrange", 4, write, setRange},
	{"incr", 2, write, func(c *conn, args []string) { increment(c, args[1], 1) }},
	{"decr", 2, write, func(c *conn, args []string) { increment(c, args[1], -1) }},
	{"incrby", 3, write, incrBy},
	{"decrby", 3, write, decrBy},
	{"incrbyfloat", 3, write, incrByFloat},
}

// setValue replaces a key of any type with a string that does not expire.
func (s *Server) setValue(key, value string) {
	s.db.expires.Delete(key)
	s.db.set(key, value)
	s.touch(key)
}

func replyString(c *conn, value string, exists bool) {
	if exists {
		c.w.Bulk(value)
	} else {
		c.w.Null()
	}
}

func get(c *conn, args []string) {
	value, exists, ok := lookupString(c, args[1])
	if !ok {
		return
	}
	if exists {
		c.srv.stats.hits++
	} else {
		c.srv.stats.misses++
	}
	replyString(c, value, exists)
}

// parseExpiry converts an option such as EX 10 to milliseconds since 1970. It
// replies with an error if the value is not valid.
func (c *conn) parseExpiry(command, option, value string) (at int64, ok bool) {
	unit := int64(1000)
	if option[0] == 'p' {
		unit, option = 1, option[1:]
	}
	n, ok := intArg(c, value)
	if !ok {
		return 0, false
	}
	at, ok = c.expiryTime(n, unit, option == "exat" || option == "xat")
	if n <= 0 || !ok {
		c.w.Error("ERR invalid expire time in '" + command + "' command")
		return 0, false
	}
	return at, true
}

func setString(c *conn, args []string) {
	key, value := args[1], args[2]
	var nx, xx, keepTTL, returnOld, expires bool
	var unit, when string
	for i := 3; i < len(args); i++ {
		switch option := strings.ToLower(args[i]); {
		case option == "nx" && !xx:
			nx = true
		case option == "xx" && !nx:
			xx = true
		case option == "get":
			returnOld = true
		case option == "keepttl" && !expires:
			keepTTL = true
		case (option == "ex" || option == "px" || option == "exat" || option == "pxat") &&
			!expires && !keepTTL && i+1 < len(args):
			expires = true
			unit, when = option, args[i+1]
			i++
		default:
			c.w.Error(errSyntax)
			return
		}
	}
	var at int64
	if expires {
		var ok bool
		if at, ok = c.parseExpiry("set", unit, when); !ok {
			return
		}
	}

	s := c.srv
	var old string
	var exists bool
	if returnOld {
		var ok bool
		if old, exists, ok = lookupString(c, key); !ok {
			return
		}
	} else if nx || xx || keepTTL {
		exists = s.db.get(key) != nil
	}

	if nx && exists || xx && !exists {
		replyString(c, old, exists && returnOld)
		return
	}
	if keepTTL {
		s.db.set(key, value)
		s.touch(key)
	} else {
		s.setValue(key, value)
	}
	if expires {
		s.db.expires.Set(key, at)
		s.logInstead("SET", key, value, "PXAT", strconv.FormatInt(at, 10))
	}
	if returnOld {
		replyString(c, old, exists)
	} else {
		c.w.Simple("OK")
	}
}

func setNX(c *conn, args []string) {
	missing := c.srv.db.get(args[1]) == nil
	if missing {
		c.srv.setValue(args[1], args[2])
	}
	c.w.Bool(missing)
}

func setWithExpiry(unit int64) func(*conn, []string) {
	return func(c *conn, args []string) {
		n, ok := intArg(c, args[2])
		if !ok {
			return
		}
		at, ok := c.expiryTime(n, unit, false)
		if n <= 0 || !ok {
			c.w.Error("ERR invalid expire time in '" + strings.ToLower(args[0]) + "' command")
			return
		}
		c.srv.setValue(args[1], args[3])
		c.srv.db.expires.Set(args[1], at)
		c.srv.logInstead("SET", args[1], args[3], "PXAT", strconv.FormatInt(at, 10))
		c.w.Simple("OK")
	}
}

func getSet(c *conn, args []string) {
	if old, exists, ok := lookupString(c, args[1]); ok {
		c.srv.setValue(args[1], args[2])
		replyString(c, old, exists)
	}
}

func getDel(c *conn, args []string) {
	value, exists, ok := lookupString(c, args[1])
	if !ok {
		return
	}
	if exists {
		c.srv.db.delete(args[1])
		c.srv.touch(args[1])
	}
	replyString(c, value, exists)
}

func getEx(c *conn, args []string) {
	key := args[1]
	var at int64
	option := ""
	if len(args) > 2 {
		option = strings.ToLower(args[2])
	}
	switch {
	case len(args) == 2:
	case len(args) == 3 && option == "persist":
	case len(args) == 4 && (option == "ex" || option == "px" || option == "exat" || option == "pxat"):
		var ok bool
		if at, ok = c.parseExpiry("getex", option, args[3]); !ok {
			return
		}
	default:
		c.w.Error(errSyntax)
		return
	}
	value, exists, ok := lookupString(c, key)
	if !ok {
		return
	}
	if exists && at != 0 {
		c.srv.setExpiry(key, at)
	} else if exists && option == "persist" && c.srv.db.expires.Delete(key) {
		c.srv.touch(key)
		c.srv.logInstead("PERSIST", key)
	}
	replyString(c, value, exists)
}

func mget(c *conn, args []string) {
	c.w.Array(len(args) - 1)
	for _, key := range args[1:] {
		value, isString := c.srv.db.get(key).(string)
		replyString(c, value, isString)
	}
}

func mset(c *conn, args []string) {
	if len(args)%2 == 0 {
		c.w.Error("ERR wrong number of arguments for 'mset' command")
		return
	}
	for i := 1; i < len(args); i += 2 {
		c.srv.setValue(args[i], args[i+1])
	}
	c.w.Simple("OK")
}

func msetNX(c *conn, args []string) {
	if len(args)%2 == 0 {
		c.w.Error("ERR wrong number of arguments for 'msetnx' command")
		return
	}
	for i := 1; i < len(args); i += 2 {
		if c.srv.db.get(args[i]) != nil {
			c.w.Int(0)
			return
		}
	}
	for i := 1; i < len(args); i += 2 {
		c.srv.setValue(args[i], args[i+1])
	}
	c.w.Int(1)
}

func appendString(c *conn, args []string) {
	value, _, ok := lookupString(c, args[1])
	if !ok {
		return
	}
	if len(value)+len(args[2]) > resp.DefaultMaxBulk {
		c.w.Error(errTooLong)
		return
	}
	value += args[2]
	c.srv.db.set(args[1], value)
	c.srv.touch(args[1])
	c.w.Int(int64(len(value)))
}

func strlen(c *conn, args []string) {
	if value, _, ok := lookupString(c, args[1]); ok {
		c.w.Int(int64(len(value)))
	}
}

func getRange(c *conn, args []string) {
	start, ok := intArg(c, args[2])
	if !ok {
		return
	}
	stop, ok := intArg(c, args[3])
	if !ok {
		return
	}
	value, _, ok := lookupString(c, args[1])
	if !ok {
		return
	}
	// Unlike in the ranges of lists, a stop before the start of the string means
	// its first byte.
	if n := int64(len(value)); start >= 0 || stop >= 0 || start <= stop {
		if stop < 0 {
			stop = max(stop+n, 0)
		}
		from, to := span(start, stop, len(value))
		c.w.Bulk(value[from:to])
		return
	}
	c.w.Bulk("")
}

func setRange(c *conn, args []string) {
	offset, ok := intArg(c, args[2])
	if !ok {
		return
	}
	if offset < 0 {
		c.w.Error("ERR offset is out of range")
		return
	}
	value, _, ok := lookupString(c, args[1])
	if !ok {
		return
	}
	patch := args[3]
	if patch == "" {
		c.w.Int(int64(len(value)))
		return
	}
	if offset > resp.DefaultMaxBulk-int64(len(patch)) {
		c.w.Error(errTooLong)
		return
	}
	end := int(offset) + len(patch)
	data := make([]byte, max(len(value), end))
	copy(data, value)
	copy(data[offset:], patch)
	c.srv.db.set(args[1], string(data))
	c.srv.touch(args[1])
	c.w.Int(int64(len(data)))
}

func incrBy(c *conn, args []string) {
	if n, ok := intArg(c, args[2]); ok {
		increment(c, args[1], n)
	}
}

func decrBy(c *conn, args []string) {
	n, ok := intArg(c, args[2])
	if !ok {
		return
	}
	if n == math.MinInt64 {
		c.w.Error("ERR decrement would overflow")
		return
	}
	increment(c, args[1], -n)
}

func increment(c *conn, key string, by int64) {
	value, exists, ok := lookupString(c, key)
	if !ok {
		return
	}
	n := int64(0)
	if exists {
		if n, ok = intArg(c, value); !ok {
			return
		}
	}
	if n, ok = addInt(n, by); !ok {
		c.w.Error(errOverflow)
		return
	}
	c.srv.db.set(key, strconv.FormatInt(n, 10))
	c.srv.touch(key)
	c.w.Int(n)
}

func incrByFloat(c *conn, args []string) {
	key := args[1]
	value, exists, ok := lookupString(c, key)
	if !ok {
		return
	}
	f := 0.0
	if exists {
		if f, ok = floatArg(c, value); !ok {
			return
		}
	}
	by, ok := floatArg(c, args[2])
	if !ok {
		return
	}
	f += by
	if math.IsNaN(f) || math.IsInf(f, 0) {
		c.w.Error(errNaN)
		return
	}
	// Log the result, so that replaying the log cannot round differently.
	result := strconv.FormatFloat(f, 'f', -1, 64)
	c.srv.db.set(key, result)
	c.srv.touch(key)
	c.srv.logInstead("SET", key, result, "KEEPTTL")
	c.w.Bulk(result)
}
