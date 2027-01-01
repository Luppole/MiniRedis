package server

import (
	"math"
	"strings"

	"github.com/Luppole/MiniRedis/internal/resp"
)

var zsetCommands = []command{
	{"zadd", -4, write, zadd},
	{"zincrby", 4, write, zincrBy},
	{"zrem", -3, write, zrem},
	{"zscore", 3, 0, zscore},
	{"zmscore", -3, 0, zmscore},
	{"zcard", 2, 0, zcard},
	{"zrank", 3, 0, zrankCommand(false)},
	{"zrevrank", 3, 0, zrankCommand(true)},
	{"zcount", 4, 0, zcountCommand(scoreInterval, errScoreRange)},
	{"zlexcount", 4, 0, zcountCommand(lexInterval, errLexRange)},
}

// zsetFor returns the sorted set at a key and creates it if necessary. The
// caller must add a member.
func zsetFor(c *conn, key string) *zset {
	if z, ok := c.srv.db.get(key).(*zset); ok {
		return z
	}
	z := newZset()
	c.srv.db.set(key, z)
	return z
}

type zaddOptions struct{ nx, xx, gt, lt, changed, incr bool }

func zadd(c *conn, args []string) {
	var o zaddOptions
	i := 2
options:
	for ; i < len(args); i++ {
		switch strings.ToLower(args[i]) {
		case "nx":
			o.nx = true
		case "xx":
			o.xx = true
		case "gt":
			o.gt = true
		case "lt":
			o.lt = true
		case "ch":
			o.changed = true
		case "incr":
			o.incr = true
		default:
			break options
		}
	}
	pairs := args[i:]
	switch {
	case len(pairs) == 0 || len(pairs)%2 != 0:
		c.w.Error(errSyntax)
		return
	case o.nx && o.xx:
		c.w.Error("ERR XX and NX options at the same time are not compatible")
		return
	case o.gt && o.lt || o.nx && (o.gt || o.lt):
		c.w.Error("ERR GT, LT, and/or NX options at the same time are not compatible")
		return
	case o.incr && len(pairs) > 2:
		c.w.Error("ERR INCR option supports a single increment-element pair")
		return
	}
	// Check all scores first, so that an error leaves the set unchanged.
	scores := make([]float64, len(pairs)/2)
	for i := range scores {
		var ok bool
		if scores[i], ok = floatArg(c, pairs[2*i]); !ok {
			return
		}
	}
	if _, ok := lookup[*zset](c, args[1]); !ok {
		return
	}
	if o.incr {
		zaddIncr(c, args[1], pairs[1], scores[0], o)
		return
	}

	added, updated := int64(0), int64(0)
	for i, score := range scores {
		switch c.srv.zaddOne(c, args[1], pairs[2*i+1], score, o) {
		case zaddAdded:
			added++
		case zaddUpdated:
			updated++
		}
	}
	if added+updated > 0 {
		c.srv.touch(args[1])
	}
	if o.changed {
		added += updated
	}
	c.w.Int(added)
}

type zaddResult int

const (
	zaddSkipped zaddResult = iota // an option such as NX ruled it out
	zaddSame                      // it already had that score
	zaddAdded
	zaddUpdated
)

func (s *Server) zaddOne(c *conn, key, member string, score float64, o zaddOptions) zaddResult {
	z, _ := s.db.get(key).(*zset)
	old, exists := z.score(member)
	switch {
	case exists && (o.nx || o.gt && score <= old || o.lt && score >= old), !exists && o.xx:
		return zaddSkipped
	case exists && score == old:
		return zaddSame
	}
	zsetFor(c, key).set(member, score)
	if exists {
		return zaddUpdated
	}
	return zaddAdded
}

// zaddIncr implements ZINCRBY and ZADD with INCR, which reply with the new
// score, or with null if an option ruled the change out.
func zaddIncr(c *conn, key, member string, by float64, o zaddOptions) {
	z, _ := c.srv.db.get(key).(*zset)
	old, _ := z.score(member)
	score := old + by
	if math.IsNaN(score) {
		c.w.Error("ERR resulting score is not a number (NaN)")
		return
	}
	switch c.srv.zaddOne(c, key, member, score, o) {
	case zaddSkipped:
		c.w.Null()
		return
	case zaddAdded, zaddUpdated:
		c.srv.touch(key)
		c.srv.logInstead("ZADD", key, resp.FormatFloat(score), member)
	}
	c.w.Double(score)
}

func zincrBy(c *conn, args []string) {
	by, ok := floatArg(c, args[2])
	if !ok {
		return
	}
	if _, ok := lookup[*zset](c, args[1]); ok {
		zaddIncr(c, args[1], args[3], by, zaddOptions{})
	}
}

func zrem(c *conn, args []string) {
	z, ok := lookup[*zset](c, args[1])
	if !ok {
		return
	}
	removed := int64(0)
	for _, member := range args[2:] {
		if z.remove(member) {
			removed++
		}
	}
	if removed > 0 {
		c.srv.shrunk(args[1], z.size())
	}
	c.w.Int(removed)
}

func replyScore(c *conn, score float64, exists bool) {
	if exists {
		c.w.Double(score)
	} else {
		c.w.Null()
	}
}

func zscore(c *conn, args []string) {
	if z, ok := lookup[*zset](c, args[1]); ok {
		score, exists := z.score(args[2])
		replyScore(c, score, exists)
	}
}

func zmscore(c *conn, args []string) {
	z, ok := lookup[*zset](c, args[1])
	if !ok {
		return
	}
	c.w.Array(len(args) - 2)
	for _, member := range args[2:] {
		score, exists := z.score(member)
		replyScore(c, score, exists)
	}
}

func zcard(c *conn, args []string) {
	if z, ok := lookup[*zset](c, args[1]); ok {
		c.w.Int(int64(z.size()))
	}
}

func zrankCommand(reverse bool) func(*conn, []string) {
	return func(c *conn, args []string) {
		z, ok := lookup[*zset](c, args[1])
		if !ok {
			return
		}
		score, exists := z.score(args[2])
		if !exists {
			c.w.Null()
			return
		}
		rank := z.order.Rank(score, args[2])
		if reverse {
			rank = z.size() - 1 - rank
		}
		c.w.Int(int64(rank))
	}
}

type parseInterval func(low, high string) (interval, bool)

func zcountCommand(parse parseInterval, problem string) func(*conn, []string) {
	return func(c *conn, args []string) {
		in, ok := parse(args[2], args[3])
		if !ok {
			c.w.Error(problem)
			return
		}
		if z, ok := lookup[*zset](c, args[1]); ok {
			from, to := z.ranks(in)
			c.w.Int(int64(to - from))
		}
	}
}
