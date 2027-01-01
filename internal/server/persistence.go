package server

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Luppole/MiniRedis/internal/aof"
	"github.com/Luppole/MiniRedis/internal/resp"
)

var persistenceCommands = []command{
	{"bgrewriteaof", 1, noMulti, bgRewriteAOF},
}

// load restores the data from the log and keeps the log open.
func (s *Server) load() error {
	if s.cfg.AOFPath == "" {
		return nil
	}
	start := time.Now()
	s.loading, s.db.keepExpired = true, true
	log, err := aof.Open(s.cfg.AOFPath, s.cfg.Fsync, s.log, s.replay)
	s.loading, s.db.keepExpired = false, false
	if err != nil {
		return err
	}
	s.aof = log
	s.log.Info("loaded the data", "file", s.cfg.AOFPath, "keys", s.db.values.Len(),
		"took", time.Since(start).Round(time.Millisecond))
	return nil
}

// replay runs a command from the log.
func (s *Server) replay(args []string) error {
	cmd := lookupCommand(args[0])
	if cmd == nil {
		return errors.New("unknown command")
	}
	if !cmd.validArity(len(args)) {
		return errors.New("wrong number of arguments")
	}
	s.call(s.loader, cmd, args)
	reply := s.loader.w.Bytes()
	if len(reply) > 0 && reply[0] == '-' {
		return errors.New(strings.TrimSpace(string(reply[1:])))
	}
	s.loader.w.Reset()
	return nil
}

func bgRewriteAOF(c *conn, _ []string) {
	switch {
	case c.srv.aof == nil:
		c.w.Error("ERR the append only file is disabled")
	case !c.srv.startRewrite():
		c.w.Error("ERR Background append only file rewriting already in progress")
	default:
		c.w.Simple("Background append only file rewriting started")
	}
}

// rewriteIfNeeded compacts the log once it has doubled in size.
func (s *Server) rewriteIfNeeded() {
	if s.aof == nil {
		return
	}
	size, base := s.aof.Size()
	if size >= s.cfg.RewriteMinSize && size >= 2*base {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.startRewrite()
	}
}

// startRewrite replaces the log with the shortest one that gives the same data.
// The caller holds mu.
//
// Redis forks for this, and the child process writes a frozen copy of the
// memory. Go cannot fork, so the snapshot is encoded here, while clients wait.
// Only the slow part, writing it to the disk, happens in the background.
func (s *Server) startRewrite() bool {
	if !s.aof.StartRewrite() {
		return false
	}
	start := time.Now()
	snapshot := s.snapshot()
	paused := time.Since(start)
	s.wg.Go(func() {
		if err := s.aof.FinishRewrite(snapshot); err != nil {
			s.log.Error("cannot compact the log", "error", err)
			return
		}
		s.log.Info("compacted the log", "bytes", len(snapshot),
			"paused", paused.Round(time.Microsecond), "took", time.Since(start).Round(time.Millisecond))
	})
	return true
}

// snapshot encodes the data as commands that recreate it.
func (s *Server) snapshot() []byte {
	var out []byte
	for key, value := range s.db.values.All() {
		at, expires := s.db.expires.Get(key)
		if expires && at <= s.db.now {
			continue
		}
		switch v := value.(type) {
		case string:
			out = resp.AppendCommand(out, "SET", key, v)
		case *list:
			batch := newBatch(&out, "RPUSH", key)
			for i := range v.Len() {
				batch.add(v.At(i))
			}
			batch.flush()
		case *hash:
			batch := newBatch(&out, "HSET", key)
			for field, value := range v.All() {
				batch.add(field, value)
			}
			batch.flush()
		case *set:
			batch := newBatch(&out, "SADD", key)
			for member := range v.All() {
				batch.add(member)
			}
			batch.flush()
		case *zset:
			batch := newBatch(&out, "ZADD", key)
			for member, score := range v.scores.All() {
				batch.add(resp.FormatFloat(score), member)
			}
			batch.flush()
		}
		if expires {
			out = resp.AppendCommand(out, "PEXPIREAT", key, strconv.FormatInt(at, 10))
		}
	}
	return out
}

// batch splits the elements of a collection over commands of a limited size.
type batch struct {
	out  *[]byte
	args []string
}

func newBatch(out *[]byte, command, key string) *batch {
	return &batch{out, []string{command, key}}
}

func (b *batch) add(args ...string) {
	b.args = append(b.args, args...)
	if len(b.args) >= 128 {
		b.flush()
	}
}

func (b *batch) flush() {
	if len(b.args) > 2 {
		*b.out = resp.AppendCommand(*b.out, b.args...)
		b.args = b.args[:2]
	}
}

func (s *Server) persistenceInfo() [][2]any {
	if s.aof == nil {
		return [][2]any{{"aof_enabled", 0}}
	}
	status := "ok"
	if s.aof.Failed() {
		status = "err"
	}
	size, base := s.aof.Size()
	return [][2]any{
		{"aof_enabled", 1},
		{"aof_current_size", size},
		{"aof_base_size", base},
		{"aof_last_write_status", status},
	}
}
