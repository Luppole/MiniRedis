package server

import (
	"math/rand/v2"
	"strings"

	"github.com/Luppole/MiniRedis/internal/dict"
	"github.com/Luppole/MiniRedis/internal/glob"
)

var setCommands = []command{
	{"sadd", -3, write, sadd},
	{"srem", -3, write, srem},
	{"smembers", 2, 0, smembers},
	{"sismember", 3, 0, sismember},
	{"smismember", -3, 0, smismember},
	{"scard", 2, 0, scard},
	{"smove", 4, write, smove},
	{"spop", -2, write, spop},
	{"srandmember", -2, 0, srandmember},
	{"sinter", -2, 0, combineCommand(intersect)},
	{"sunion", -2, 0, combineCommand(union)},
	{"sdiff", -2, 0, combineCommand(difference)},
	{"sinterstore", -3, write, combineStoreCommand(intersect)},
	{"sunionstore", -3, write, combineStoreCommand(union)},
	{"sdiffstore", -3, write, combineStoreCommand(difference)},
	{"sintercard", -3, 0, sinterCard},
	{"sscan", -3, 0, sscan},
}

func sadd(c *conn, args []string) {
	members, ok := lookup[*set](c, args[1])
	if !ok {
		return
	}
	if members == nil {
		members = dict.New[struct{}]()
		c.srv.db.set(args[1], members)
	}
	added := int64(0)
	for _, member := range args[2:] {
		if members.Set(member, struct{}{}) {
			added++
		}
	}
	if added > 0 {
		c.srv.touch(args[1])
	}
	c.w.Int(added)
}

func srem(c *conn, args []string) {
	members, ok := lookup[*set](c, args[1])
	if !ok {
		return
	}
	removed := int64(0)
	for _, member := range args[2:] {
		if members.Delete(member) {
			removed++
		}
	}
	if removed > 0 {
		c.srv.shrunk(args[1], members.Len())
	}
	c.w.Int(removed)
}

func replySet(c *conn, members *set) {
	c.w.Set(members.Len())
	for member := range members.All() {
		c.w.Bulk(member)
	}
}

func smembers(c *conn, args []string) {
	if members, ok := lookup[*set](c, args[1]); ok {
		replySet(c, members)
	}
}

func sismember(c *conn, args []string) {
	if members, ok := lookup[*set](c, args[1]); ok {
		c.w.Bool(members.Has(args[2]))
	}
}

func smismember(c *conn, args []string) {
	members, ok := lookup[*set](c, args[1])
	if !ok {
		return
	}
	c.w.Array(len(args) - 2)
	for _, member := range args[2:] {
		c.w.Bool(members.Has(member))
	}
}

func scard(c *conn, args []string) {
	if members, ok := lookup[*set](c, args[1]); ok {
		c.w.Int(int64(members.Len()))
	}
}

func smove(c *conn, args []string) {
	from, to, member := args[1], args[2], args[3]
	source, ok := lookup[*set](c, from)
	if !ok {
		return
	}
	if source == nil {
		c.w.Int(0)
		return
	}
	target, ok := lookup[*set](c, to)
	if !ok {
		return
	}
	if !source.Has(member) || from == to {
		c.w.Bool(source.Has(member))
		return
	}
	source.Delete(member)
	c.srv.shrunk(from, source.Len())
	if target == nil {
		target = dict.New[struct{}]()
		c.srv.db.set(to, target)
	}
	target.Set(member, struct{}{})
	c.srv.touch(to)
	c.w.Int(1)
}

func spop(c *conn, args []string) {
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
	members, ok := lookup[*set](c, args[1])
	if !ok {
		return
	}
	n := int(min(count, int64(members.Len())))
	if many {
		c.w.Set(n)
	} else if n == 0 {
		c.w.Null()
	}
	if n == 0 {
		return
	}
	// Log which members were removed rather than the random choice.
	removal := []string{"SREM", args[1]}
	for range n {
		member, _ := members.Random()
		members.Delete(member)
		removal = append(removal, member)
		c.w.Bulk(member)
	}
	c.srv.shrunk(args[1], members.Len())
	c.srv.logInstead(removal...)
}

// srandmember returns random members without removing them. A negative count
// means that members can repeat.
func srandmember(c *conn, args []string) {
	if len(args) > 3 {
		c.w.Error(errSyntax)
		return
	}
	count, many := int64(1), len(args) == 3
	if many {
		var ok bool
		if count, ok = intArg(c, args[2]); !ok {
			return
		}
		if count < -maxRandom {
			c.w.Error("ERR value is out of range")
			return
		}
	}
	members, ok := lookup[*set](c, args[1])
	switch {
	case !ok:
	case members == nil && many:
		c.w.Array(0)
	case members == nil:
		c.w.Null()
	case !many:
		member, _ := members.Random()
		c.w.Bulk(member)
	case count < 0:
		c.w.Array(int(-count))
		for range -count {
			member, _ := members.Random()
			c.w.Bulk(member)
		}
	default:
		n := int(min(count, int64(members.Len())))
		c.w.Array(n)
		for _, i := range sample(members.Len(), n) {
			member, _ := members.At(i)
			c.w.Bulk(member)
		}
	}
}

// maxRandom bounds the replies that SRANDMEMBER can be asked to make up out of
// a small set.
const maxRandom = 1 << 24

// sample picks k different numbers below n. This is Floyd's algorithm, whose
// cost depends only on k.
func sample(n, k int) []int {
	chosen := make(map[int]bool, k)
	picks := make([]int, 0, k)
	for i := n - k; i < n; i++ {
		pick := rand.IntN(i + 1)
		if chosen[pick] {
			pick = i
		}
		chosen[pick] = true
		picks = append(picks, pick)
	}
	rand.Shuffle(k, func(i, j int) { picks[i], picks[j] = picks[j], picks[i] })
	return picks
}

// lookupSets returns the sets at several keys, with nil for missing ones.
func lookupSets(c *conn, keys []string) ([]*set, bool) {
	sets := make([]*set, len(keys))
	for i, key := range keys {
		var ok bool
		if sets[i], ok = lookup[*set](c, key); !ok {
			return nil, false
		}
	}
	return sets, true
}

// intersect looks up the members of the smallest set in all the others.
func intersect(sets []*set) *set {
	smallest := sets[0]
	for _, s := range sets {
		if s.Len() < smallest.Len() {
			smallest = s
		}
	}
	result := dict.New[struct{}]()
next:
	for member := range smallest.All() {
		for _, s := range sets {
			if s != smallest && !s.Has(member) {
				continue next
			}
		}
		result.Set(member, struct{}{})
	}
	return result
}

func union(sets []*set) *set {
	result := dict.New[struct{}]()
	for _, s := range sets {
		for member := range s.All() {
			result.Set(member, struct{}{})
		}
	}
	return result
}

// difference returns the members of the first set that are in no other.
func difference(sets []*set) *set {
	result := dict.New[struct{}]()
next:
	for member := range sets[0].All() {
		for _, s := range sets[1:] {
			if s.Has(member) {
				continue next
			}
		}
		result.Set(member, struct{}{})
	}
	return result
}

func combineCommand(combine func([]*set) *set) func(*conn, []string) {
	return func(c *conn, args []string) {
		if sets, ok := lookupSets(c, args[1:]); ok {
			replySet(c, combine(sets))
		}
	}
}

func combineStoreCommand(combine func([]*set) *set) func(*conn, []string) {
	return func(c *conn, args []string) {
		sets, ok := lookupSets(c, args[2:])
		if !ok {
			return
		}
		result := combine(sets)
		storeCollection(c, args[1], result, result.Len())
	}
}

// storeCollection replaces a key with the result of a command and replies with
// its size. An empty result removes the key.
func storeCollection(c *conn, key string, value any, size int) {
	existed := c.srv.db.get(key) != nil
	c.srv.db.delete(key)
	if size > 0 {
		c.srv.db.set(key, value)
	}
	if existed || size > 0 {
		c.srv.touch(key)
	}
	c.w.Int(int64(size))
}

// numberedKeys splits arguments of the form: count, that many keys, the rest.
func numberedKeys(c *conn, args []string, command string) (keys, rest []string, ok bool) {
	n, ok := parseInt(args[0])
	if !ok || n <= 0 {
		if ok && command != "" {
			c.w.Error("ERR at least 1 input key is needed for '" + command + "' command")
		} else if command != "" {
			c.w.Error(errNotInteger)
		} else {
			c.w.Error("ERR numkeys should be greater than 0")
		}
		return nil, nil, false
	}
	if n > int64(len(args)-1) {
		if command != "" {
			c.w.Error(errSyntax)
		} else {
			c.w.Error("ERR Number of keys can't be greater than number of args")
		}
		return nil, nil, false
	}
	return args[1 : n+1], args[n+1:], true
}

func sinterCard(c *conn, args []string) {
	keys, rest, ok := numberedKeys(c, args[1:], "")
	if !ok {
		return
	}
	limit := int64(0)
	if len(rest) > 0 {
		if len(rest) != 2 || !strings.EqualFold(rest[0], "limit") {
			c.w.Error(errSyntax)
			return
		}
		if limit, ok = parseInt(rest[1]); !ok || limit < 0 {
			c.w.Error("ERR LIMIT can't be negative")
			return
		}
	}
	sets, ok := lookupSets(c, keys)
	if !ok {
		return
	}
	n := int64(intersect(sets).Len())
	if limit > 0 {
		n = min(n, limit)
	}
	c.w.Int(n)
}

func sscan(c *conn, args []string) {
	options, ok := parseScan(c, args[2], args[3:])
	if !ok {
		return
	}
	members, ok := lookup[*set](c, args[1])
	if !ok {
		return
	}
	var items []string
	next := members.Scan(options.cursor, options.count, func(member string, _ struct{}) {
		if glob.Match(options.pattern, member) {
			items = append(items, member)
		}
	})
	replyScan(c, next, items)
}
