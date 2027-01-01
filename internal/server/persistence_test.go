package server

import (
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Luppole/MiniRedis/internal/resp"
)

// contents describes all the data in a form that can be compared. Elements of
// unordered types are sorted.
func contents(s *Server) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.updateClock()
	var lines []string
	for _, key := range s.db.values.Keys() {
		value := s.db.get(key)
		if value == nil {
			continue
		}
		var items []string
		switch v := value.(type) {
		case string:
			items = []string{v}
		case *list:
			for i := range v.Len() {
				items = append(items, v.At(i))
			}
		case *hash:
			for field, value := range v.All() {
				items = append(items, field+"="+value)
			}
			slices.Sort(items)
		case *set:
			items = v.Keys()
			slices.Sort(items)
		case *zset:
			for node := v.order.At(0); node != nil; node = node.Next() {
				items = append(items, node.Member+"="+resp.FormatFloat(node.Score))
			}
		}
		at, _ := s.db.expires.Get(key)
		lines = append(lines, key+" "+typeName(value)+" "+strconv.Quote(strings.Join(items, ","))+" "+strconv.FormatInt(at, 10))
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// TestRestart runs random commands, and checks that a server that loads the log
// ends up with exactly the same data. Half of the time the log is compacted
// while commands keep arriving.
func TestRestart(t *testing.T) {
	for round := range 30 {
		path := filepath.Join(t.TempDir(), "log")
		s, addr := start(t, Config{AOFPath: path, Fsync: "no"})
		c := dial(t, addr)
		seed := rand.Uint64()
		g := generator{rand.New(rand.NewPCG(seed, 0))}
		for i := range 600 {
			switch g.IntN(30) {
			case 0:
				c.do("SPOP", g.key("t"), "2")
			case 1:
				c.do("SET", g.key("s"), "short", "PX", "1")
			case 2:
				c.do("MULTI")
			case 3:
				c.do("EXEC")
			case 4:
				c.do("BLPOP", g.key("l"), "0.001")
			default:
				c.do(g.command()...)
			}
			if round%2 == 0 && i == 300 {
				c.do("DISCARD")
				c.expect("BGREWRITEAOF", "Background append only file rewriting started")
			}
		}
		time.Sleep(5 * time.Millisecond) // until the short-lived keys are gone
		want := contents(s)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}

		restarted, _ := start(t, Config{AOFPath: path})
		if got := contents(restarted); got != want {
			t.Fatalf("seed %d\nbefore:\n%s\nafter:\n%s", seed, want, got)
		}
	}
}

// TestRealRedisLoadsTheLog starts Redis with a log that MiniRedis wrote.
func TestRealRedisLoadsTheLog(t *testing.T) {
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server is not installed")
	}
	dir := t.TempDir()
	s, addr := start(t, Config{AOFPath: filepath.Join(dir, "appendonly.aof")})
	c := dial(t, addr)
	fill := func(suffix string) {
		c.do("SET", "s"+suffix, "1", "EX", "1000")
		c.do("RPUSH", "l"+suffix, "a", "b")
		c.do("HSET", "h"+suffix, "f", "v")
		c.do("SADD", "t"+suffix, "a", "b", "c")
		c.do("SPOP", "t"+suffix)
		c.do("MULTI")
		c.do("ZADD", "z"+suffix, "1.5", "a", "inf", "b")
		c.do("EXEC")
	}
	fill("1")
	c.do("BGREWRITEAOF")
	fill("2")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	redis := dial(t, startRedis(t, binary, "--dir", dir, "--appendonly", "yes"))
	eventually(t, "Redis has loaded the log", func() bool { return redis.do("PING") == "PONG" })
	for _, suffix := range []string{"1", "2"} {
		redis.expect("TTL s"+suffix, 1000)
		redis.expect("LRANGE l"+suffix+" 0 -1", array("a", "b"))
		redis.expect("HGET h"+suffix+" f", "v")
		redis.expect("SCARD t"+suffix, 2)
		redis.expect("ZRANGE z"+suffix+" 0 -1 WITHSCORES", array("a", "1.5", "b", "inf"))
	}
}

func TestAutomaticRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	_, addr := start(t, Config{AOFPath: path, RewriteMinSize: 10_000})
	c := dial(t, addr)
	for range 1000 {
		c.do("SET", "a", "some value")
	}
	eventually(t, "the log is compacted", func() bool {
		info, err := os.Stat(path)
		return err == nil && info.Size() < 1000
	})
	c.expect("GET a", "some value")
}

func TestRewriteWithoutLog(t *testing.T) {
	connect(t).expectError("BGREWRITEAOF", "ERR the append only file is disabled")
}

func TestUnreadableLog(t *testing.T) {
	for name, data := range map[string]string{
		"unknown command": "*1\r\n$4\r\nNOPE\r\n",
		"failing command": "*3\r\n$3\r\nSET\r\n$1\r\na\r\n$1\r\nx\r\n*2\r\n$4\r\nINCR\r\n$1\r\na\r\n",
		"wrong arguments": "*1\r\n$3\r\nSET\r\n",
	} {
		path := filepath.Join(t.TempDir(), "log")
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(Config{AOFPath: path}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// A key that expired while the server was off must not come back.
func TestExpiredWhileStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	s, addr := start(t, Config{AOFPath: path})
	c := dial(t, addr)
	c.expect("SET a 1 PX 100", "OK")
	c.expect("SET b 1", "OK")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	_, addr = start(t, Config{AOFPath: path})
	c = dial(t, addr)
	c.expect("GET a", nil)
	c.expect("GET b", "1")
}
