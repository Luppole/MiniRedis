// Package aof implements the append-only file: a log of every command that
// changed the data, which is replayed to restore it after a restart.
//
// The log contains plain RESP commands, so a real Redis server can load it.
package aof

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Luppole/MiniRedis/internal/resp"
)

// Policy says when the log is forced from the operating system to the disk.
type Policy string

// The policies trade safety for speed. A crash of the process alone loses no
// acknowledged write under any of them. A power failure can lose writes that
// were not synced yet.
const (
	Always   Policy = "always"   // before each reply
	EverySec Policy = "everysec" // once a second, in the background
	Never    Policy = "no"       // whenever the operating system decides
)

// ParsePolicy validates the name of a policy.
func ParsePolicy(s string) (Policy, error) {
	switch p := Policy(s); p {
	case Always, EverySec, Never:
		return p, nil
	}
	return "", fmt.Errorf("unknown fsync policy %q: use always, everysec or no", s)
}

// Log is an open append-only file.
//
// Appending and writing are separate steps. The server appends while it holds
// its lock, which only copies to memory. It then calls Commit without the lock.
// Under load, one Commit writes the commands of many clients together, and the
// others find their work done. This is known as group commit.
type Log struct {
	path   string
	policy Policy
	log    *slog.Logger

	// written is the sequence number, counted in bytes, up to which commands
	// have been committed.
	written atomic.Int64
	failed  atomic.Bool

	// io guards the file and is held during a write. It is taken before mu.
	io   sync.Mutex
	file *os.File
	size int64

	mu        sync.Mutex
	pending   []byte // appended but not yet written
	spare     []byte // the previous pending buffer, for reuse
	appended  int64  // the sequence number of the end of pending
	rewriting bool
	tail      []byte // everything appended since the rewrite began
	base      int64  // the size after the last rewrite
	baseAt    int64  // the value of appended at that time

	stop chan struct{}
	done chan struct{}
}

// Open replays the file at path through apply, then opens it for appending. A
// missing file is created.
//
// A crash can leave half a command, or a transaction without its end, at the
// end of the file. Open cuts that part off. Damage anywhere else is an error,
// because skipping over it would silently lose data.
func Open(path string, policy Policy, logger *slog.Logger, apply func(args []string) error) (*Log, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	size, err := replay(file, apply)
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("load %s: %w", path, err)
	}
	info, err := file.Stat()
	if err == nil && info.Size() > size {
		logger.Warn("dropping an incomplete write from the end of the log",
			"file", path, "bytes", info.Size()-size)
		err = file.Truncate(size)
	}
	if err == nil {
		_, err = file.Seek(size, io.SeekStart)
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	l := &Log{
		path: path, policy: policy, log: logger,
		file: file, size: size, base: size,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	go l.background()
	return l, nil
}

// replay applies every complete command and returns where the last one ends.
func replay(file io.Reader, apply func([]string) error) (int64, error) {
	r := resp.NewReader(file)
	var valid int64
	var transaction [][]string
	inTransaction := false
	for {
		args, err := r.ReadCommand()
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return valid, nil
		}
		if err != nil {
			return 0, fmt.Errorf("after byte %d: %w", r.Consumed(), err)
		}
		if len(args) == 0 {
			continue
		}
		switch {
		case args[0] == "MULTI":
			inTransaction = true
			continue
		case args[0] == "EXEC":
			inTransaction = false
		case inTransaction:
			transaction = append(transaction, args)
			continue
		default:
			transaction = append(transaction, args)
		}
		for _, args := range transaction {
			if err := apply(args); err != nil {
				return 0, fmt.Errorf("before byte %d: %s: %w", r.Consumed(), args[0], err)
			}
		}
		transaction = transaction[:0]
		valid = r.Consumed()
	}
}

// Append queues a command. It reaches the file with the next Commit.
func (l *Log) Append(args ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	before := len(l.pending)
	l.pending = resp.AppendCommand(l.pending, args...)
	added := l.pending[before:]
	l.appended += int64(len(added))
	if l.rewriting {
		l.tail = append(l.tail, added...)
	}
}

// Position returns the sequence number to Commit in order to cover everything
// appended so far.
func (l *Log) Position() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.appended
}

// Commit returns once the log is written up to position, and synced too if the
// policy is Always. A reply must not be sent before its commands are committed.
func (l *Log) Commit(position int64) error {
	if l.written.Load() >= position {
		return nil
	}
	l.io.Lock()
	defer l.io.Unlock()
	if l.written.Load() >= position {
		return nil // another client wrote it while this one waited
	}
	return l.write()
}

// write moves the pending commands to the file. The caller holds io.
func (l *Log) write() error {
	l.mu.Lock()
	data, position := l.pending, l.appended
	l.pending, l.spare = l.spare[:0], nil
	l.mu.Unlock()

	_, err := l.file.Write(data)
	if err == nil && l.policy == Always {
		err = l.file.Sync()
	}
	if err != nil {
		l.undo(data, err)
		return err
	}

	l.size += int64(len(data))
	l.written.Store(position)
	l.failed.Store(false)
	l.mu.Lock()
	if cap(data) <= 1<<20 {
		l.spare = data
	}
	l.mu.Unlock()
	return nil
}

// undo removes a partial write, and puts the commands back to be tried again.
func (l *Log) undo(data []byte, cause error) {
	if !l.failed.Swap(true) {
		l.log.Error("cannot write the log, refusing changes until it works again", "error", cause)
	}
	if err := l.file.Truncate(l.size); err != nil {
		l.log.Error("cannot remove a partial write from the log", "error", err)
	}
	if _, err := l.file.Seek(l.size, io.SeekStart); err != nil {
		l.log.Error("cannot seek in the log", "error", err)
	}
	l.mu.Lock()
	l.pending = append(data, l.pending...)
	l.mu.Unlock()
}

// Failed reports whether the last write failed, for example on a full disk.
func (l *Log) Failed() bool { return l.failed.Load() }

// background syncs once a second, and retries after a failed write.
func (l *Log) background() {
	defer close(l.done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
		}
		if l.Commit(l.Position()) != nil || l.policy != EverySec {
			continue
		}
		l.io.Lock()
		file := l.file
		l.io.Unlock()
		// A sync can be slow, so it runs without the lock. If a rewrite
		// replaces the file meanwhile, the new one is already synced.
		if err := file.Sync(); err != nil && !errors.Is(err, os.ErrClosed) {
			l.log.Error("cannot sync the log", "error", err)
		}
	}
}

// Size returns the size of the file, now and after the last rewrite.
func (l *Log) Size() (now, base int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.base + l.appended - l.baseAt, l.base
}

// StartRewrite begins to replace the file with a shorter one. The caller must
// prevent appends from before it takes the snapshot until StartRewrite returns.
// It reports false if a rewrite is already running.
func (l *Log) StartRewrite() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rewriting {
		return false
	}
	l.rewriting = true
	l.tail = nil
	return true
}

// FinishRewrite writes the snapshot, which holds commands that recreate the
// data as it was at StartRewrite, followed by the commands appended since.
//
// The new file is built on the side and then renamed over the old one, so a
// crash at any moment leaves one complete file.
func (l *Log) FinishRewrite(snapshot []byte) (err error) {
	tmp, err := os.OpenFile(l.path+".rewrite", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		l.abandonRewrite()
		return err
	}
	defer func() {
		if err != nil {
			l.abandonRewrite()
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(snapshot); err != nil {
		return err
	}
	// The bulk is synced before the log is locked, so that clients wait only
	// for the short tail.
	if err := tmp.Sync(); err != nil {
		return err
	}

	l.io.Lock()
	defer l.io.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := tmp.Write(l.tail); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), l.path); err != nil {
		return err
	}
	syncDir(filepath.Dir(l.path))

	_ = l.file.Close()
	l.file = tmp
	l.size = int64(len(snapshot) + len(l.tail))
	// Pending commands are already in the new file, either as part of the
	// snapshot or in the tail.
	l.pending = l.pending[:0]
	l.written.Store(l.appended)
	l.failed.Store(false)
	l.base, l.baseAt = l.size, l.appended
	l.rewriting, l.tail = false, nil
	return nil
}

func (l *Log) abandonRewrite() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rewriting, l.tail = false, nil
}

// syncDir makes a rename durable. Not every system supports it, and the data
// itself is safe either way.
func syncDir(path string) {
	if dir, err := os.Open(path); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
}

// Close writes and syncs what is left.
func (l *Log) Close() error {
	close(l.stop)
	<-l.done
	err := l.Commit(l.Position())
	l.io.Lock()
	defer l.io.Unlock()
	return errors.Join(err, l.file.Sync(), l.file.Close())
}
