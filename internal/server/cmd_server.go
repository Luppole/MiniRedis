package server

import (
	"strconv"
	"strings"
	"time"
)

var serverCommands = []command{
	{"dbsize", 1, 0, func(c *conn, _ []string) { c.w.Int(int64(c.srv.db.values.Len())) }},
	{"flushdb", -1, write, flush},
	{"flushall", -1, write, flush},
	{"time", 1, 0, serverTime},
}

func flush(c *conn, args []string) {
	if len(args) > 2 || len(args) == 2 && !strings.EqualFold(args[1], "sync") && !strings.EqualFold(args[1], "async") {
		c.w.Error(errSyntax)
		return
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
