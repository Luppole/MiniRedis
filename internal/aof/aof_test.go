package aof

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Luppole/MiniRedis/internal/resp"
)

// open opens a log and returns the commands that were in it.
func open(t *testing.T, path string, policy Policy) (*Log, []string) {
	t.Helper()
	var replayed []string
	l, err := Open(path, policy, slog.New(slog.DiscardHandler), func(args []string) error {
		replayed = append(replayed, strings.Join(args, " "))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return l, replayed
}

func appendAll(t *testing.T, l *Log, commands ...string) {
	t.Helper()
	for _, command := range commands {
		l.Append(strings.Fields(command)...)
	}
	if err := l.Commit(l.Position()); err != nil {
		t.Fatal(err)
	}
}

func closeLog(t *testing.T, l *Log) {
	t.Helper()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

func expect(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func encode(commands ...string) string {
	var data []byte
	for _, command := range commands {
		data = resp.AppendCommand(data, strings.Fields(command)...)
	}
	return string(data)
}

func TestReopen(t *testing.T) {
	for _, policy := range []Policy{Always, EverySec, Never} {
		path := filepath.Join(t.TempDir(), "log")
		l, _ := open(t, path, policy)
		appendAll(t, l, "SET a 1", "SET b 2")
		closeLog(t, l)
		l, got := open(t, path, policy)
		expect(t, got, "SET a 1", "SET b 2")
		appendAll(t, l, "DEL a")
		closeLog(t, l)
		l, got = open(t, path, policy)
		expect(t, got, "SET a 1", "SET b 2", "DEL a")
		closeLog(t, l)
	}
}

// TestCrash cuts the file after every possible byte, as a crash could. Each
// time, the log must open with all complete commands, with no part of a
// transaction that did not finish, and must be usable afterwards.
func TestCrash(t *testing.T) {
	first, transaction, last := encode("SET a 1"), encode("MULTI", "SET b 2", "SET c 3", "EXEC"), encode("SET d 4")
	data := first + transaction + last
	path := filepath.Join(t.TempDir(), "log")
	for n := range len(data) + 1 {
		if err := os.WriteFile(path, []byte(data[:n]), 0o600); err != nil {
			t.Fatal(err)
		}
		var want []string
		if n >= len(first) {
			want = append(want, "SET a 1")
		}
		if n >= len(first+transaction) {
			want = append(want, "SET b 2", "SET c 3")
		}
		if n == len(data) {
			want = append(want, "SET d 4")
		}
		l, got := open(t, path, Never)
		expect(t, got, want...)
		appendAll(t, l, "SET e 5")
		closeLog(t, l)
		l, got = open(t, path, Never)
		expect(t, got, append(want, "SET e 5")...)
		closeLog(t, l)
	}
}

func TestDamageIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	data := encode("SET a 1") + "garbage\x00" + encode("SET b 2")
	data = strings.Replace(data, "garbage", "*1\r\ngarbage", 1)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(path, Never, slog.New(slog.DiscardHandler), func([]string) error { return nil })
	if err == nil {
		t.Fatal("no error")
	}
	if after, _ := os.ReadFile(path); string(after) != data {
		t.Error("the damaged file was changed")
	}
}

func TestRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	l, _ := open(t, path, EverySec)
	appendAll(t, l, "SET a 1", "SET a 2")
	l.Append("SET", "a", "3") // not committed, but part of the snapshot
	if !l.StartRewrite() {
		t.Fatal("cannot start")
	}
	if l.StartRewrite() {
		t.Error("two rewrites at once")
	}
	appendAll(t, l, "SET b 1")
	l.Append("SET", "c", "1") // not committed
	if err := l.FinishRewrite([]byte(encode("SET a 3"))); err != nil {
		t.Fatal(err)
	}
	now, base := l.Size()
	if info, _ := os.Stat(path); now != info.Size() || base != now {
		t.Errorf("Size = %d, %d, but the file has %d bytes", now, base, info.Size())
	}
	appendAll(t, l, "SET d 1")
	closeLog(t, l)
	l, got := open(t, path, EverySec)
	expect(t, got, "SET a 3", "SET b 1", "SET c 1", "SET d 1")
	closeLog(t, l)
}

// TestConcurrentCommits checks that a command is in the file as soon as its
// Commit returns, while many clients commit at once.
func TestConcurrentCommits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	l, _ := open(t, path, Always)
	var wg sync.WaitGroup
	for client := range 20 {
		wg.Go(func() {
			for i := range 50 {
				key := fmt.Sprintf("key-%d-%d", client, i)
				l.Append("SET", key, "x")
				if err := l.Commit(l.Position()); err != nil {
					t.Error(err)
				}
				if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), key) {
					t.Errorf("%s is not in the file: %v", key, err)
				}
			}
		})
	}
	wg.Wait()
	closeLog(t, l)
	l, got := open(t, path, Always)
	if len(got) != 1000 {
		t.Errorf("replayed %d commands, want 1000", len(got))
	}
	closeLog(t, l)
}

// TestWriteFailure makes writes fail by closing the file, which stands in for a
// full disk.
func TestWriteFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	l, _ := open(t, path, Never)
	appendAll(t, l, "SET a 1")
	good := l.file
	l.io.Lock()
	l.file, _ = os.Open(path) // read-only
	l.io.Unlock()

	l.Append("SET", "b", "2")
	if l.Commit(l.Position()) == nil || !l.Failed() {
		t.Error("the failure was not reported")
	}
	l.Append("SET", "c", "3")

	l.io.Lock()
	_ = l.file.Close()
	l.file = good
	l.io.Unlock()
	appendAll(t, l, "SET d 4")
	if l.Failed() {
		t.Error("still failed after a successful write")
	}
	closeLog(t, l)
	l, got := open(t, path, Never)
	expect(t, got, "SET a 1", "SET b 2", "SET c 3", "SET d 4")
	closeLog(t, l)
}
