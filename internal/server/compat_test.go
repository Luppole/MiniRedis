package server

import (
	"fmt"
	"math/rand/v2"
	"net"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestSameAsRedis sends the same random commands to MiniRedis and to a real
// Redis server, and compares every reply. It is skipped if redis-server is not
// installed.
//
// A failure prints the seed and the commands that lead to it.
func TestSameAsRedis(t *testing.T) {
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server is not installed")
	}
	redisAddr := startRedis(t, binary)
	rounds := 300
	if testing.Short() {
		rounds = 30
	}
	_, addr := start(t, Config{})
	ours, theirs := dial(t, addr), dial(t, redisAddr)

	for range rounds {
		seed := rand.Uint64()
		g := generator{rand.New(rand.NewPCG(seed, 0))}
		ours.do("FLUSHALL")
		theirs.do("FLUSHALL")
		var history []string
		for range 200 {
			args := g.command()
			history = append(history, fmt.Sprintf("%q", args))
			got, want := ours.do(args...), theirs.do(args...)
			if unordered[args[0]] {
				sortReply(got)
				sortReply(want)
			}
			if !same(args[0], got, want) {
				t.Fatalf("seed %d\n%s\nMiniRedis: %#v\nRedis:     %#v",
					seed, strings.Join(history[max(0, len(history)-15):], "\n"), got, want)
			}
		}
	}
}

// same compares two replies. The servers read the clock at slightly different
// times, so a number of seconds may be off by one.
func same(command string, got, want any) bool {
	if command == "TTL" || command == "EXPIRETIME" {
		a, ok1 := got.(int)
		b, ok2 := want.(int)
		return ok1 && ok2 && a-b <= 1 && b-a <= 1
	}
	return equal(got, want)
}

func startRedis(t *testing.T, binary string, options ...string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	_, port, _ := net.SplitHostPort(addr)
	args := []string{"--port", port, "--bind", "127.0.0.1", "--save", "", "--dir", t.TempDir()}
	cmd := exec.Command(binary, append(args, options...)...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	eventually(t, "Redis accepts connections", func() bool {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
		}
		return err == nil
	})
	return addr
}

// unordered lists the commands that reply with elements in no particular order.
var unordered = map[string]bool{
	"SMEMBERS": true, "SINTER": true, "SUNION": true, "SDIFF": true,
	"KEYS": true, "HKEYS": true, "HVALS": true, "HGETALL": true,
}

func sortReply(reply any) {
	if items, ok := reply.([]any); ok {
		slices.SortFunc(items, func(a, b any) int {
			return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
		})
	}
}

// generator makes up commands. It uses few different keys, members and numbers,
// so that the commands affect each other. Some are wrong on purpose.
type generator struct{ *rand.Rand }

func (g generator) pick(choices ...string) string { return choices[g.IntN(len(choices))] }

// key usually returns a key meant for one type, and sometimes one of another.
func (g generator) key(kind string) string {
	if g.IntN(20) == 0 {
		kind = g.pick("s", "l", "h", "t", "z")
	}
	return kind + strconv.Itoa(g.IntN(3))
}

func (g generator) member() string { return string(rune('a' + g.IntN(8))) }

func (g generator) int() string {
	if g.IntN(40) == 0 {
		return g.pick("x", "", "+1", "007", "1.5", "9223372036854775807", "-9223372036854775808", "9223372036854775808")
	}
	return strconv.Itoa(g.IntN(14) - 5)
}

// small is for arguments where versions of Redis disagree about huge numbers.
// For example, Redis 8 cuts the index of LSET to 32 bits, so that LSET with
// -9223372036854775808 changes the first element.
func (g generator) small() string {
	if g.IntN(40) == 0 {
		return g.pick("x", "", "+1", "007", "1.5")
	}
	return strconv.Itoa(g.IntN(14) - 5)
}

func (g generator) score() string {
	if g.IntN(20) == 0 {
		return g.pick("inf", "-inf", "+inf", "nan", "x")
	}
	return strconv.FormatFloat(float64(g.IntN(20)-6)/2, 'f', -1, 64)
}

// weight is never zero. Zero times an infinite score is undefined, and what
// ZINTERSTORE of Redis makes of it depends on which input is the smallest.
func (g generator) weight() string { return g.pick("1", "2", "0.5", "-1.5", "nan", "x") }

func (g generator) scoreBound() string { return g.pick("", "", "(") + g.score() }

func (g generator) lexBound() string {
	if g.IntN(4) == 0 {
		return g.pick("-", "+", "x")
	}
	return g.pick("[", "(") + g.member()
}

// some returns between one and three results of f.
func (g generator) some(f func() string) []string {
	items := make([]string, 1+g.IntN(3))
	for i := range items {
		items[i] = f()
	}
	return items
}

func (g generator) pairs(first, second func() string) []string {
	var items []string
	for range 1 + g.IntN(3) {
		items = append(items, first(), second())
	}
	return items
}

// maybe returns the arguments half of the time.
func (g generator) maybe(args ...string) []string {
	if g.IntN(2) == 0 {
		return nil
	}
	return args
}

func (g generator) keys(kind string) []string {
	return g.some(func() string { return g.key(kind) })
}

func (g generator) command() []string {
	s, l, h, t, z := g.key("s"), g.key("l"), g.key("h"), g.key("t"), g.key("z")
	m, n := g.member(), g.int()
	join := func(first []string, rest ...[]string) []string {
		return slices.Concat(append([][]string{first}, rest...)...)
	}
	commands := []func() []string{
		// Keys
		func() []string {
			return join([]string{g.pick("DEL", "EXISTS", "UNLINK")}, g.keys(g.pick("s", "l", "h", "t", "z")))
		},
		func() []string { return []string{"TYPE", g.pick(s, l, h, t, z)} },
		func() []string { return []string{"RENAME", s, g.key("s")} },
		func() []string { return []string{g.pick("RENAMENX", "RENAME"), z, g.key("z")} },
		func() []string { return join([]string{"COPY", g.pick(l, h, t, z), g.key("l")}, g.maybe("REPLACE")) },
		func() []string { return []string{"KEYS", g.pick("*", "s*", "?1", "[a-l]*", "[^s]?", "\\z0", "*[0-1]")} },
		func() []string { return []string{"DBSIZE"} },
		func() []string {
			return join([]string{"EXPIRE", g.pick(s, l, z), g.pick("100", "200", "300", "-1", "x")}, g.maybe(g.pick("NX", "XX")))
		},
		func() []string { return []string{"PERSIST", g.pick(s, l, z)} },
		func() []string { return []string{"TTL", g.pick(s, l, z)} },
		// GT and LT compare with the current expiry. With times that count from
		// now, a tie in one server could be a millisecond apart in the other.
		func() []string {
			return join([]string{"EXPIREAT", g.pick(s, l, z), g.pick("88888888888", "99999999999")}, g.maybe(g.pick("NX", "XX", "GT", "LT")))
		},
		func() []string { return []string{"EXPIRETIME", h} },
		// Strings
		func() []string {
			return join([]string{"SET", s, g.pick(n, m)}, g.maybe(g.pick("NX", "XX", "KEEPTTL", "GET")), g.maybe(g.pick("EX", "PX"), g.pick("100000", "100000", "0", "x")))
		},
		func() []string { return []string{g.pick("GET", "STRLEN", "GETDEL"), s} },
		func() []string { return []string{g.pick("SETNX", "GETSET", "APPEND"), s, n} },
		func() []string { return join([]string{"MGET"}, g.keys("s")) },
		func() []string { return join([]string{"MSET"}, g.pairs(func() string { return g.key("s") }, g.int)) },
		func() []string { return join([]string{"MSETNX"}, g.pairs(func() string { return g.key("s") }, g.int)) },
		func() []string { return []string{"GETRANGE", s, n, g.int()} },
		func() []string { return []string{"SETRANGE", s, g.pick("0", "1", "3", "-1", "x"), g.pick("", "zz")} },
		func() []string { return []string{g.pick("INCR", "DECR"), s} },
		func() []string { return []string{g.pick("INCRBY", "DECRBY"), s, n} },
		// Redis adds these with 80-bit precision, so they get keys without huge
		// numbers.
		func() []string { return []string{"INCRBYFLOAT", "float", g.score()} },
		func() []string { return []string{"SET", "float", g.score()} },
		func() []string { return join([]string{"GETEX", s}, g.maybe("PERSIST")) },
		// Lists
		func() []string { return join([]string{g.pick("LPUSH", "RPUSH")}, []string{l}, g.some(g.member)) },
		func() []string { return join([]string{g.pick("LPUSH", "RPUSH")}, []string{l}, g.some(g.member)) },
		func() []string { return join([]string{g.pick("LPUSHX", "RPUSHX")}, []string{l}, g.some(g.member)) },
		func() []string { return join([]string{g.pick("LPOP", "RPOP"), l}, g.maybe(n)) },
		func() []string { return []string{"LRANGE", l, n, g.int()} },
		func() []string { return []string{"LLEN", l} },
		func() []string { return []string{"LINDEX", l, n} },
		func() []string { return []string{"LSET", l, g.small(), m} },
		func() []string { return []string{"LINSERT", l, g.pick("BEFORE", "AFTER", "x"), m, g.member()} },
		func() []string { return []string{"LREM", l, g.small(), m} },
		func() []string { return []string{"LTRIM", l, n, g.int()} },
		func() []string {
			return []string{"LMOVE", l, g.key("l"), g.pick("LEFT", "RIGHT"), g.pick("LEFT", "RIGHT")}
		},
		func() []string { return []string{"RPOPLPUSH", l, g.key("l")} },
		// Hashes
		func() []string { return join([]string{g.pick("HSET", "HMSET"), h}, g.pairs(g.member, g.int)) },
		func() []string { return []string{"HSETNX", h, m, n} },
		func() []string { return []string{g.pick("HGET", "HEXISTS", "HSTRLEN"), h, m} },
		func() []string { return join([]string{g.pick("HMGET", "HDEL"), h}, g.some(g.member)) },
		func() []string { return []string{g.pick("HLEN", "HKEYS", "HVALS", "HGETALL"), h} },
		func() []string { return []string{"HINCRBY", h, m, n} },
		func() []string { return []string{"HINCRBYFLOAT", "hfloat", m, g.score()} },
		func() []string { return []string{"HSET", "hfloat", m, g.score()} },
		// Sets
		func() []string {
			return join([]string{g.pick("SADD", "SADD", "SREM", "SMISMEMBER"), t}, g.some(g.member))
		},
		func() []string { return []string{"SISMEMBER", t, m} },
		func() []string { return []string{g.pick("SCARD", "SMEMBERS"), t} },
		func() []string { return []string{"SMOVE", t, g.key("t"), m} },
		func() []string { return join([]string{g.pick("SINTER", "SUNION", "SDIFF")}, g.keys("t")) },
		func() []string {
			return join([]string{g.pick("SINTERSTORE", "SUNIONSTORE", "SDIFFSTORE"), t}, g.keys("t"))
		},
		func() []string { return join([]string{"SINTERCARD", "2", t, g.key("t")}, g.maybe("LIMIT", n)) },
		// Sorted sets
		func() []string {
			return join([]string{"ZADD", z}, g.maybe(g.pick("NX", "XX", "GT", "LT")), g.maybe("CH"), g.pairs(g.score, g.member))
		},
		func() []string { return join([]string{"ZADD", z}, g.pairs(g.score, g.member)) },
		func() []string {
			return join([]string{"ZADD", z}, g.maybe(g.pick("NX", "XX", "GT", "LT")), []string{"INCR", g.score(), m})
		},
		func() []string { return []string{"ZINCRBY", z, g.score(), m} },
		func() []string { return join([]string{g.pick("ZREM", "ZMSCORE"), z}, g.some(g.member)) },
		func() []string { return []string{g.pick("ZSCORE", "ZRANK", "ZREVRANK"), z, m} },
		func() []string { return []string{"ZCARD", z} },
		func() []string {
			return []string{g.pick("ZCOUNT", "ZREMRANGEBYSCORE"), z, g.scoreBound(), g.scoreBound()}
		},
		func() []string { return []string{"ZREMRANGEBYRANK", z, n, g.int()} },
		func() []string {
			return join([]string{g.pick("ZRANGE", "ZREVRANGE"), z, n, g.int()}, g.maybe("WITHSCORES"))
		},
		func() []string {
			return join([]string{"ZRANGE", z, n, g.int()}, g.maybe("REV"), g.maybe("LIMIT", "0", "1"))
		},
		func() []string {
			return join([]string{g.pick("ZRANGEBYSCORE", "ZREVRANGEBYSCORE"), z, g.scoreBound(), g.scoreBound()}, g.maybe("WITHSCORES"), g.maybe("LIMIT", n, g.int()))
		},
		func() []string {
			return join([]string{"ZRANGE", z, g.scoreBound(), g.scoreBound(), "BYSCORE"}, g.maybe("REV"), g.maybe("LIMIT", n, g.int()), g.maybe("WITHSCORES"))
		},
		func() []string { return join([]string{g.pick("ZPOPMIN", "ZPOPMAX"), z}, g.maybe(n)) },
		func() []string {
			return join([]string{g.pick("ZUNIONSTORE", "ZINTERSTORE"), z, "2", g.key("z"), g.pick(t, g.key("z"))},
				g.maybe("WEIGHTS", g.weight(), "2"), g.maybe("AGGREGATE", g.pick("SUM", "MIN", "MAX", "x")))
		},
		// Members are only sorted alphabetically if their scores are equal, so
		// these use keys of their own.
		func() []string { return []string{"ZADD", "lex", "0", m, "0", g.member()} },
		func() []string {
			return []string{g.pick("ZREMRANGEBYLEX", "ZLEXCOUNT"), "lex", g.lexBound(), g.lexBound()}
		},
		func() []string {
			return join([]string{g.pick("ZRANGEBYLEX", "ZREVRANGEBYLEX"), "lex", g.lexBound(), g.lexBound()}, g.maybe("LIMIT", n, g.int()))
		},
	}
	return commands[g.IntN(len(commands))]()
}
