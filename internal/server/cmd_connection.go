package server

import (
	"strings"
)

var connectionCommands = []command{
	{"ping", -1, 0, ping},
	{"echo", 2, 0, func(c *conn, args []string) { c.w.Bulk(args[1]) }},
	{"quit", -1, beforeAuth, quit},
}

func ping(c *conn, args []string) {
	if len(args) > 2 {
		c.w.Error("ERR wrong number of arguments for 'ping' command")
		return
	}
	message := strings.Join(args[1:], "")
	switch {
	case len(args) == 2:
		c.w.Bulk(message)
	default:
		c.w.Simple("PONG")
	}
}

func quit(c *conn, _ []string) {
	c.quit = true
	c.w.Simple("OK")
}
