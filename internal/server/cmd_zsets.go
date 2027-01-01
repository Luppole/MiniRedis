package server

import (
	"math"
	"strings"

	"github.com/Luppole/MiniRedis/internal/glob"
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
	{"zrange", -4, 0, zrange},
	{"zrevrange", -4, 0, zrevrange},
	{"zrangebyscore", -4, 0, zrangeByCommand("byscore", false)},
	{"zrevrangebyscore", -4, 0, zrangeByCommand("byscore", true)},
	{"zrangebylex", -4, 0, zrangeByCommand("bylex", false)},
	{"zrevrangebylex", -4, 0, zrangeByCommand("bylex", true)},
	{"zremrangebyrank", 4, write, zremRangeByRank},
	{"zremrangebyscore", 4, write, zremRangeCommand(scoreInterval, errScoreRange)},
	{"zremrangebylex", 4, write, zremRangeCommand(lexInterval, errLexRange)},
	{"zpopmin", -2, write, zpopCommand(false)},
	{"zpopmax", -2, write, zpopCommand(true)},
	{"zunionstore", -4, write, zcombineStore},
	{"zinterstore", -4, write, zcombineStore},
	{"zscan", -3, 0, zscan},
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

// zrangeQuery is what all of the ZRANGE commands come down to.
type zrangeQuery struct {
	by            string // "", "byscore" or "bylex"
	reverse       bool
	withScores    bool
	limited       bool
	offset, count int64
}

func zrange(c *conn, args []string) {
	var q zrangeQuery
	if !q.parseOptions(c, args[4:], true) {
		return
	}
	q.run(c, args[1], args[2], args[3])
}

func zrevrange(c *conn, args []string) {
	q := zrangeQuery{reverse: true}
	if len(args) > 4 {
		if len(args) > 5 || !strings.EqualFold(args[4], "withscores") {
			c.w.Error(errSyntax)
			return
		}
		q.withScores = true
	}
	q.run(c, args[1], args[2], args[3])
}

func zrangeByCommand(by string, reverse bool) func(*conn, []string) {
	return func(c *conn, args []string) {
		q := zrangeQuery{by: by, reverse: reverse}
		if q.parseOptions(c, args[4:], false) {
			q.run(c, args[1], args[2], args[3])
		}
	}
}

// parseOptions reads the options after the range. Only ZRANGE itself lets the
// client choose the kind and the direction.
func (q *zrangeQuery) parseOptions(c *conn, options []string, choose bool) bool {
	q.count = -1
	for i := 0; i < len(options); i++ {
		switch option := strings.ToLower(options[i]); {
		case option == "withscores":
			q.withScores = true
		case option == "limit" && i+2 < len(options):
			var ok bool
			if q.offset, q.count, ok = rangeArgs(c, options[i+1:]); !ok {
				return false
			}
			q.limited = true
			i += 2
		case choose && option == "rev":
			q.reverse = true
		case choose && (option == "byscore" || option == "bylex"):
			q.by = option
		default:
			c.w.Error(errSyntax)
			return false
		}
	}
	if q.limited && q.by == "" {
		c.w.Error("ERR syntax error, LIMIT is only supported in combination with either BYSCORE or BYLEX")
		return false
	}
	if q.withScores && q.by == "bylex" {
		c.w.Error("ERR syntax error, WITHSCORES not supported in combination with BYLEX")
		return false
	}
	return true
}

func (q *zrangeQuery) run(c *conn, key, start, stop string) {
	var first, last int64
	var in interval
	var ok bool
	if q.by == "" {
		first, last, ok = rangeArgs(c, []string{start, stop})
	} else {
		if q.reverse {
			start, stop = stop, start
		}
		problem := errScoreRange
		if q.by == "bylex" {
			in, ok = lexInterval(start, stop)
			problem = errLexRange
		} else {
			in, ok = scoreInterval(start, stop)
		}
		if !ok {
			c.w.Error(problem)
		}
	}
	if !ok {
		return
	}
	z, ok := lookup[*zset](c, key)
	if !ok {
		return
	}

	var from, to int
	if q.by != "" {
		from, to = z.ranks(in)
	} else {
		from, to = span(first, last, z.size())
		if q.reverse {
			from, to = z.size()-to, z.size()-from
		}
	}
	from, to = q.limit(from, to)
	q.reply(c, z, from, to)
}

// limit applies LIMIT to a range of ranks. In reverse, it counts from the end.
func (q *zrangeQuery) limit(from, to int) (int, int) {
	if !q.limited {
		return from, to
	}
	size := int64(to - from)
	if q.offset < 0 || q.offset >= size {
		return 0, 0
	}
	n := size - q.offset
	if q.count >= 0 {
		n = min(n, q.count)
	}
	if q.reverse {
		to -= int(q.offset)
		return to - int(n), to
	}
	from += int(q.offset)
	return from, from + int(n)
}

func (q *zrangeQuery) reply(c *conn, z *zset, from, to int) {
	n := to - from
	pairs := q.withScores && c.w.RESP3 // version 3 nests each member and score
	if q.withScores && !pairs {
		c.w.Array(2 * n)
	} else {
		c.w.Array(n)
	}
	if n == 0 {
		return
	}
	first := from
	if q.reverse {
		first = to - 1
	}
	node := z.order.At(first)
	for range n {
		if pairs {
			c.w.Array(2)
		}
		c.w.Bulk(node.Member)
		if q.withScores {
			c.w.Double(node.Score)
		}
		if q.reverse {
			node = node.Prev()
		} else {
			node = node.Next()
		}
	}
}

// removeRanks removes the members in a range of ranks and returns how many.
func (s *Server) removeRanks(key string, z *zset, from, to int) int {
	if from == to {
		return 0
	}
	node := z.order.At(from)
	for range to - from {
		next := node.Next()
		z.remove(node.Member)
		node = next
	}
	s.shrunk(key, z.size())
	return to - from
}

func zremRangeByRank(c *conn, args []string) {
	start, stop, ok := rangeArgs(c, args[2:])
	if !ok {
		return
	}
	if z, ok := lookup[*zset](c, args[1]); ok {
		from, to := span(start, stop, z.size())
		c.w.Int(int64(c.srv.removeRanks(args[1], z, from, to)))
	}
}

func zremRangeCommand(parse parseInterval, problem string) func(*conn, []string) {
	return func(c *conn, args []string) {
		in, ok := parse(args[2], args[3])
		if !ok {
			c.w.Error(problem)
			return
		}
		if z, ok := lookup[*zset](c, args[1]); ok {
			from, to := z.ranks(in)
			c.w.Int(int64(c.srv.removeRanks(args[1], z, from, to)))
		}
	}
}

func zpopCommand(highest bool) func(*conn, []string) {
	return func(c *conn, args []string) {
		if len(args) > 3 {
			c.w.Error(errSyntax)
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
		z, ok := lookup[*zset](c, args[1])
		if !ok {
			return
		}
		n := int(min(count, int64(z.size())))
		from, to := 0, n
		if highest {
			from, to = z.size()-n, z.size()
		}
		q := zrangeQuery{reverse: highest, withScores: true}
		if c.w.RESP3 && !many && n == 1 {
			node := z.order.At(from)
			c.w.Array(2) // a single pair is not nested
			c.w.Bulk(node.Member)
			c.w.Double(node.Score)
		} else {
			q.reply(c, z, from, to)
		}
		c.srv.removeRanks(args[1], z, from, to)
	}
}

// zcombineStore implements ZUNIONSTORE and ZINTERSTORE. Plain sets can take
// part too, with a score of 1 for every member.
func zcombineStore(c *conn, args []string) {
	command := strings.ToLower(args[0])
	keys, options, ok := numberedKeys(c, args[2:], command)
	if !ok {
		return
	}
	inputs := make([]map[string]float64, len(keys))
	for i, key := range keys {
		inputs[i] = make(map[string]float64)
		switch v := c.srv.db.get(key).(type) {
		case nil:
		case *zset:
			for member, score := range v.scores.All() {
				inputs[i][member] = score
			}
		case *set:
			for member := range v.All() {
				inputs[i][member] = 1
			}
		default:
			c.w.Error(errWrongType)
			return
		}
	}

	weights := make([]float64, len(keys))
	for i := range weights {
		weights[i] = 1
	}
	aggregate := "sum"
	for len(options) > 0 {
		switch option := strings.ToLower(options[0]); {
		case option == "weights" && len(options) > len(keys):
			for i := range weights {
				if weights[i], ok = parseFloat(options[i+1]); !ok {
					c.w.Error("ERR weight value is not a float")
					return
				}
			}
			options = options[len(keys)+1:]
		case option == "aggregate" && len(options) > 1:
			aggregate = strings.ToLower(options[1])
			if aggregate != "sum" && aggregate != "min" && aggregate != "max" {
				c.w.Error(errSyntax)
				return
			}
			options = options[2:]
		default:
			c.w.Error(errSyntax)
			return
		}
	}

	totals := make(map[string]float64)
	seen := make(map[string]int)
	for i, input := range inputs {
		for member, score := range input {
			score = zeroIfNaN(score * weights[i])
			if seen[member]++; seen[member] > 1 {
				score = combineScores(aggregate, totals[member], score)
			}
			totals[member] = score
		}
	}
	result := newZset()
	for member, score := range totals {
		if command == "zunionstore" || seen[member] == len(keys) {
			result.set(member, score)
		}
	}
	storeCollection(c, args[1], result, result.size())
}

func combineScores(aggregate string, a, b float64) float64 {
	switch aggregate {
	case "min":
		return min(a, b)
	case "max":
		return max(a, b)
	}
	return zeroIfNaN(a + b)
}

// zeroIfNaN replaces undefined results such as 0 times infinity, which could
// not be sorted.
func zeroIfNaN(f float64) float64 {
	if math.IsNaN(f) {
		return 0
	}
	return f
}

func zscan(c *conn, args []string) {
	options, ok := parseScan(c, args[2], args[3:])
	if !ok {
		return
	}
	z, ok := lookup[*zset](c, args[1])
	if !ok {
		return
	}
	var items []string
	next := uint64(0)
	if z != nil {
		next = z.scores.Scan(options.cursor, options.count, func(member string, score float64) {
			if glob.Match(options.pattern, member) {
				items = append(items, member, resp.FormatFloat(score))
			}
		})
	}
	replyScan(c, next, items)
}
