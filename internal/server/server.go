// Package server implements the database: the network side, the keyspace and
// the commands.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"
)

// Version is the version of MiniRedis.
const Version = "1.0.0"

// compatVersion is the Redis version reported to clients, which some of them
// use to decide what they can send.
const compatVersion = "7.0.0"

// Config holds the settings of a Server. The zero value asks for no password, and allows any number of clients.
type Config struct {
	Password   string // required from clients unless empty
	MaxClients int    // connections beyond this are refused, unless zero
	Logger     *slog.Logger
}

// Server is a database that serves clients over the Redis protocol.
//
// Each client has its own goroutine, which reads commands and writes replies.
// The commands themselves run one at a time, under mu. That gives the same
// guarantee as the single thread of Redis: every command is atomic.
type Server struct {
	cfg     Config
	log     *slog.Logger
	started time.Time

	wg   sync.WaitGroup // clients and background work
	stop chan struct{}

	mu       sync.Mutex // guards everything below
	db       *keyspace
	listener net.Listener
	closed   bool
	conns    map[*conn]struct{}
	nextID   int64

	channels map[string]map[*conn]struct{} // pub/sub subscribers
	patterns map[string]map[*conn]struct{}
	watchers map[string]map[*conn]struct{} // clients that WATCH a key
	blocked  map[string][]*waiter          // clients in BLPOP, oldest first
	ready    []string                      // keys that got elements some of them wait for

	// The state of the command that is running.
	changed     bool       // it modified something
	propagate   [][]string // what to log instead of the command itself
	inExec      bool
	multiLogged bool

	stats struct {
		connections, commands, expired, hits, misses int64
	}
}

// New creates a Server with an empty database.
func New(cfg Config) (*Server, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	s := &Server{
		cfg:      cfg,
		log:      cfg.Logger,
		started:  time.Now(),
		stop:     make(chan struct{}),
		conns:    make(map[*conn]struct{}),
		channels: make(map[string]map[*conn]struct{}),
		patterns: make(map[string]map[*conn]struct{}),
		watchers: make(map[string]map[*conn]struct{}),
		blocked:  make(map[string][]*waiter),
	}
	s.db = newKeyspace(s.keyExpired)
	s.wg.Go(s.background)
	return s, nil
}

// Serve accepts clients until Close is called, and then returns nil. It closes
// the listener.
func (s *Server) Serve(listener net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return listener.Close()
	}
	s.listener = listener
	s.mu.Unlock()

	for {
		nc, err := listener.Accept()
		if err != nil {
			select {
			case <-s.stop:
				return nil
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// Most likely there are no file descriptors left. Waiting lets
			// some clients leave.
			s.log.Error("cannot accept a client", "error", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		s.accept(nc)
	}
}

func (s *Server) accept(nc net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		_ = nc.Close()
		return
	}
	if s.cfg.MaxClients > 0 && len(s.conns) >= s.cfg.MaxClients {
		_ = nc.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = nc.Write([]byte("-ERR max number of clients reached\r\n"))
		_ = nc.Close()
		return
	}
	s.nextID++
	s.stats.connections++
	c := newConn(s, nc, s.nextID)
	s.conns[c] = struct{}{}
	s.wg.Go(c.serve)
}

// Close disconnects every client.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.stop)
	if s.listener != nil {
		_ = s.listener.Close()
	}
	for c := range s.conns {
		_ = c.net.Close()
	}
	s.mu.Unlock()

	s.wg.Wait()
	return nil
}

// ListenAndServe serves on a TCP address until the context is cancelled.
//
// The address is claimed before anything else is set up.
func ListenAndServe(ctx context.Context, addr string, cfg Config) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	s, err := New(cfg)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	s.log.Info("ready to accept connections", "address", listener.Addr().String())

	stopped := make(chan error, 1)
	cancel := context.AfterFunc(ctx, func() { stopped <- s.Close() })
	err = s.Serve(listener)
	if cancel() {
		return errors.Join(err, s.Close())
	}
	return errors.Join(err, <-stopped)
}

// dispatch checks a command from a client and runs it, or queues it if the
// client is in a transaction. The caller holds mu.
func (s *Server) dispatch(c *conn, args []string) {
	s.stats.commands++
	cmd, problem := s.check(c, args)
	if problem != "" {
		c.w.Error(problem)
		c.multi.broken = true
		return
	}
	if c.multi.active && !cmd.has(controlsMulti) {
		c.multi.queue = append(c.multi.queue, queuedCommand{cmd, args})
		c.w.Simple("QUEUED")
		return
	}
	s.db.updateClock()
	s.call(c, cmd, args)
	s.serveBlocked()
}

// check finds a command and returns the reason it cannot run, if there is one.
func (s *Server) check(c *conn, args []string) (cmd *command, problem string) {
	cmd = lookupCommand(args[0])
	if cmd == nil {
		if !c.authenticated {
			return nil, errNoAuth
		}
		return nil, unknownCommand(args)
	}
	switch {
	case !cmd.validArity(len(args)):
		return nil, fmt.Sprintf("ERR wrong number of arguments for '%s' command", cmd.name)
	case !c.authenticated && !cmd.has(beforeAuth):
		return nil, errNoAuth
	case c.multi.active && cmd.has(noMulti):
		return nil, "ERR Command not allowed inside a transaction"
	case !c.w.RESP3 && c.subscriptions() > 0 && !cmd.has(whileSubscribed):
		return nil, fmt.Sprintf("ERR Can't execute '%s': only (P|S)SUBSCRIBE / (P|S)UNSUBSCRIBE / PING / QUIT / RESET are allowed in this context", cmd.name)
	}
	return cmd, ""
}

// call runs one command and logs its effect. The caller holds mu.
func (s *Server) call(c *conn, cmd *command, args []string) {
	s.changed = false
	s.propagate = nil
	cmd.run(c, args)
	switch {
	case s.propagate != nil:
		for _, args := range s.propagate {
			s.logCommand(args...)
		}
	case s.changed:
		s.logCommand(args...)
	}
}

// touch records that the running command changed a key.
func (s *Server) touch(key string) {
	s.changed = true
	for c := range s.watchers[key] {
		c.multi.conflict = true
	}
}

// logInstead replaces what is logged for the running command. Commands use it
// if running them again would not have the same result, because they depend on
// the time or on chance. It can be called more than once.
func (s *Server) logInstead(args ...string) {
	s.propagate = append(s.propagate, args)
}

func (s *Server) logCommand(args ...string) {
	if s.inExec && !s.multiLogged {
		s.multiLogged = true
		// TODO: log MULTI
	}
	_ = args // TODO: write it to a file
}

// keyExpired runs after an expired key was removed. The removal is logged, so
// that loading the log does not depend on the time at which that happens.
func (s *Server) keyExpired(key string) {
	s.stats.expired++
	changed := s.changed
	s.touch(key)
	s.changed = changed // the running command did not do this
	s.logCommand("DEL", key)
}

// background expires keys that nobody asks for.
func (s *Server) background() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
		}
		// Expire in short rounds, letting clients in between them.
		for more := true; more; {
			s.mu.Lock()
			s.db.updateClock()
			more = s.db.expireSome()
			s.mu.Unlock()
		}
	}
}
