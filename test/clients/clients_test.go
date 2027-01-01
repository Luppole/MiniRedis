// Package clients checks that MiniRedis works with go-redis, the most used
// Redis client for Go. It is a module of its own, so that MiniRedis itself has
// no dependencies.
package clients

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// startServer builds and runs the real program.
func startServer(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "miniredis")
	build := exec.Command("go", "build", "-o", binary, "./cmd/miniredis")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()

	cmd := exec.Command(binary, "-addr", addr, "-aof", filepath.Join(t.TempDir(), "log"))
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	lines := bufio.NewScanner(stderr)
	for lines.Scan() {
		if addrReady(addr) {
			go func() {
				for lines.Scan() { // keep the pipe empty
				}
			}()
			return addr
		}
	}
	t.Fatal("the server did not start")
	return ""
}

func addrReady(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		_ = conn.Close()
	}
	return err == nil
}

func TestGoRedis(t *testing.T) {
	addr := startServer(t)
	for _, protocol := range []int{2, 3} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		client := redis.NewClient(&redis.Options{Addr: addr, Protocol: protocol, ClientName: "test"})
		if err := client.FlushAll(ctx).Err(); err != nil {
			t.Fatal(err)
		}
		check(ctx, t, client)
		if err := client.Close(); err != nil {
			t.Error(err)
		}
		cancel()
	}
}

func check(ctx context.Context, t *testing.T, client *redis.Client) {
	equal := func(what string, got any, err error, want any) {
		t.Helper()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, %v, want %v", what, got, err, want)
		}
	}

	ok, err := client.Set(ctx, "a", "1", time.Minute).Result()
	equal("SET", ok, err, "OK")
	ttl, err := client.TTL(ctx, "a").Result()
	equal("TTL", ttl, err, time.Minute)
	if err := client.Get(ctx, "missing").Err(); !errors.Is(err, redis.Nil) {
		t.Errorf("GET missing: %v", err)
	}

	client.HSet(ctx, "h", "name", "Ada", "born", 1815)
	h, err := client.HGetAll(ctx, "h").Result()
	equal("HGETALL", h, err, map[string]string{"name": "Ada", "born": "1815"})

	client.ZAdd(ctx, "z", redis.Z{Score: 2.5, Member: "b"}, redis.Z{Score: 1, Member: "a"})
	z, err := client.ZRevRangeWithScores(ctx, "z", 0, -1).Result()
	equal("ZREVRANGE", z, err, []redis.Z{{Score: 2.5, Member: "b"}, {Score: 1, Member: "a"}})

	client.RPush(ctx, "l", "x", "y")
	l, err := client.BLPop(ctx, time.Second, "l").Result()
	equal("BLPOP", l, err, []string{"l", "x"})

	var n *redis.IntCmd
	_, err = client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, "n", 41, 0)
		n = p.Incr(ctx, "n")
		return nil
	})
	equal("MULTI", n.Val(), err, int64(42))

	err = client.Watch(ctx, func(tx *redis.Tx) error {
		client.Set(ctx, "n", 0, 0) // another connection interferes
		_, err := tx.TxPipelined(ctx, func(p redis.Pipeliner) error { return p.Incr(ctx, "n").Err() })
		return err
	}, "n")
	if !errors.Is(err, redis.TxFailedErr) {
		t.Errorf("WATCH: %v", err)
	}

	sub := client.Subscribe(ctx, "news")
	if _, err := sub.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	client.Publish(ctx, "news", "hello")
	message, err := sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	equal("SUBSCRIBE", message.Payload, err, "hello")
	_ = sub.Close()

	keys := 0
	for scan := client.Scan(ctx, 0, "*", 1).Iterator(); scan.Next(ctx); {
		keys++
	}
	equal("SCAN", keys, nil, 5)
}
