package server

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Luppole/MiniRedis/internal/glob"
)

var serverCommands = []command{
	{"dbsize", 1, 0, func(c *conn, _ []string) { c.w.Int(int64(c.srv.db.values.Len())) }},
	{"flushdb", -1, write, flush},
	{"flushall", -1, write, flush},
	{"time", 1, 0, serverTime},
	{"info", -1, 0, info},
	{"config", -2, 0, config},
	{"command", -1, 0, commandInfo},
}

func flush(c *conn, args []string) {
	if len(args) > 2 || len(args) == 2 && !strings.EqualFold(args[1], "sync") && !strings.EqualFold(args[1], "async") {
		c.w.Error(errSyntax)
		return
	}
	for key := range c.srv.watchers {
		if c.srv.db.values.Has(key) {
			c.srv.touch(key)
		}
	}
	c.srv.db.clear()
	c.srv.changed = true
	c.w.Simple("OK")
}

func serverTime(c *conn, _ []string) {
	now := time.Now()
	c.w.Bulks([]string{
		strconv.FormatInt(now.Unix(), 10),
		strconv.Itoa(now.Nanosecond() / 1000),
	})
}

func info(c *conn, args []string) {
	s := c.srv
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	uptime := int64(time.Since(s.started).Seconds())

	sections := []struct {
		name   string
		fields [][2]any
	}{
		{"Server", [][2]any{
			{"redis_version", compatVersion},
			{"miniredis_version", Version},
			{"redis_mode", "standalone"},
			{"go_version", runtime.Version()},
			{"uptime_in_seconds", uptime},
		}},
		{"Clients", [][2]any{
			{"connected_clients", len(s.conns)},
			{"blocked_clients", s.countBlocked()},
		}},
		{"Memory", [][2]any{
			{"used_memory", mem.HeapAlloc},
			{"used_memory_rss", mem.Sys},
		}},
		{"Persistence", s.persistenceInfo()},
		{"Stats", [][2]any{
			{"total_connections_received", s.stats.connections},
			{"total_commands_processed", s.stats.commands},
			{"expired_keys", s.stats.expired},
			{"keyspace_hits", s.stats.hits},
			{"keyspace_misses", s.stats.misses},
			{"pubsub_channels", len(s.channels)},
			{"pubsub_patterns", len(s.patterns)},
		}},
		{"Replication", [][2]any{{"role", "master"}, {"connected_slaves", 0}}},
		{"Keyspace", nil},
	}
	if keys := s.db.values.Len(); keys > 0 {
		sections[len(sections)-1].fields = [][2]any{
			{"db0", fmt.Sprintf("keys=%d,expires=%d,avg_ttl=0", keys, s.db.expires.Len())},
		}
	}

	wanted := make(map[string]bool)
	for _, arg := range args[1:] {
		wanted[strings.ToLower(arg)] = true
	}
	all := len(wanted) == 0 || wanted["all"] || wanted["default"] || wanted["everything"]
	var parts []string
	for _, section := range sections {
		if !all && !wanted[strings.ToLower(section.name)] {
			continue
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\r\n", section.name)
		for _, field := range section.fields {
			fmt.Fprintf(&b, "%v:%v\r\n", field[0], field[1])
		}
		parts = append(parts, b.String())
	}
	c.w.Bulk(strings.Join(parts, "\r\n"))
}

// config lets tools read the few settings that exist here. Settings are chosen
// when the server starts and cannot be changed later.
func config(c *conn, args []string) {
	if !strings.EqualFold(args[1], "get") || len(args) < 3 {
		unknownSubcommand(c, args)
		return
	}
	appendOnly := "no"
	if c.srv.aof != nil {
		appendOnly = "yes"
	}
	settings := [][2]string{
		{"appendfsync", string(c.srv.cfg.Fsync)},
		{"appendonly", appendOnly},
		{"databases", "1"},
		{"maxclients", strconv.Itoa(c.srv.cfg.MaxClients)},
		{"save", ""},
	}
	var found [][2]string
	for _, setting := range settings {
		for _, pattern := range args[2:] {
			if glob.Match(strings.ToLower(pattern), setting[0]) {
				found = append(found, setting)
				break
			}
		}
	}
	c.w.Map(len(found))
	for _, setting := range found {
		c.w.Bulk(setting[0])
		c.w.Bulk(setting[1])
	}
}

// commandInfo supports COMMAND COUNT and COMMAND LIST. redis-cli also asks for
// COMMAND DOCS when it starts, and accepts an empty answer.
func commandInfo(c *conn, args []string) {
	sub := ""
	if len(args) > 1 {
		sub = strings.ToLower(args[1])
	}
	var names []string
	for name, cmd := range commands {
		if name == cmd.name {
			names = append(names, name)
		}
	}
	switch sub {
	case "count":
		c.w.Int(int64(len(names)))
	case "list":
		c.w.Bulks(names)
	case "docs":
		c.w.Map(0)
	case "", "info":
		c.w.Array(0)
	default:
		unknownSubcommand(c, args)
	}
}
