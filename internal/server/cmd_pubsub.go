package server

import (
	"strings"

	"github.com/Luppole/MiniRedis/internal/glob"
	"github.com/Luppole/MiniRedis/internal/resp"
)

var pubsubCommands = []command{
	{"subscribe", -2, whileSubscribed | noMulti, func(c *conn, args []string) { c.subscribe(args[1:], false) }},
	{"psubscribe", -2, whileSubscribed | noMulti, func(c *conn, args []string) { c.subscribe(args[1:], true) }},
	{"unsubscribe", -1, whileSubscribed | noMulti, func(c *conn, args []string) { c.unsubscribe(args[1:], false) }},
	{"punsubscribe", -1, whileSubscribed | noMulti, func(c *conn, args []string) { c.unsubscribe(args[1:], true) }},
	{"publish", 3, 0, publish},
	{"pubsub", -2, 0, pubsub},
}

// subscriptions returns how many channels and patterns the client follows.
func (c *conn) subscriptions() int { return len(c.channels) + len(c.patterns) }

// topics returns the subscriptions of the client and the subscribers of the
// server, either for channels or for patterns.
func (c *conn) topics(pattern bool) (mine *map[string]struct{}, all map[string]map[*conn]struct{}) {
	if pattern {
		return &c.patterns, c.srv.patterns
	}
	return &c.channels, c.srv.channels
}

func (c *conn) subscribe(names []string, pattern bool) {
	mine, all := c.topics(pattern)
	if *mine == nil {
		*mine = make(map[string]struct{})
	}
	for _, name := range names {
		(*mine)[name] = struct{}{}
		if all[name] == nil {
			all[name] = make(map[*conn]struct{})
		}
		all[name][c] = struct{}{}
		c.confirm("subscribe", pattern, name, true)
	}
	// From here on, other clients can push messages. The confirmations go in
	// the same queue now, so that they come first. Nothing overtakes them,
	// because publishing needs the lock that this command holds.
	c.out.startPushing(&c.srv.wg)
	c.out.queue(c.w.Bytes())
	c.w.Reset()
}

func (c *conn) unsubscribe(names []string, pattern bool) {
	mine, _ := c.topics(pattern)
	if len(names) == 0 {
		for name := range *mine {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		c.confirm("unsubscribe", pattern, "", false)
		return
	}
	for _, name := range names {
		c.leave(name, pattern)
		c.confirm("unsubscribe", pattern, name, true)
	}
}

func (c *conn) leave(name string, pattern bool) {
	mine, all := c.topics(pattern)
	delete(*mine, name)
	delete(all[name], c)
	if len(all[name]) == 0 {
		delete(all, name)
	}
}

func (s *Server) unsubscribeAll(c *conn) {
	for name := range c.channels {
		c.leave(name, false)
	}
	for name := range c.patterns {
		c.leave(name, true)
	}
}

// confirm replies to a subscription change with the number that remain.
func (c *conn) confirm(kind string, pattern bool, name string, named bool) {
	if pattern {
		kind = "p" + kind
	}
	c.w.Push(3)
	c.w.Bulk(kind)
	replyString(c, name, named)
	c.w.Int(int64(c.subscriptions()))
}

// publish sends a message to everyone who follows the channel. It only queues
// the message, so a slow receiver does not hold up the others.
func publish(c *conn, args []string) {
	channel, message := args[1], args[2]
	receivers := send(c.srv.channels[channel], "message", channel, message)
	for pattern, subscribers := range c.srv.patterns {
		if glob.Match(pattern, channel) {
			receivers += send(subscribers, "pmessage", pattern, channel, message)
		}
	}
	c.w.Int(int64(receivers))
}

// send encodes the message at most once for each version of the protocol.
func send(subscribers map[*conn]struct{}, parts ...string) int {
	var encoded [2][]byte
	for c := range subscribers {
		version := c.protocol() - 2
		if encoded[version] == nil {
			w := resp.Writer{RESP3: c.w.RESP3}
			w.Push(len(parts))
			for _, part := range parts {
				w.Bulk(part)
			}
			encoded[version] = w.Bytes()
		}
		c.out.push(encoded[version])
	}
	return len(subscribers)
}

func pubsub(c *conn, args []string) {
	switch sub := strings.ToLower(args[1]); {
	case sub == "channels" && len(args) <= 3:
		pattern := "*"
		if len(args) == 3 {
			pattern = args[2]
		}
		var active []string
		for channel := range c.srv.channels {
			if glob.Match(pattern, channel) {
				active = append(active, channel)
			}
		}
		c.w.Bulks(active)
	case sub == "numsub":
		c.w.Map(len(args) - 2)
		for _, channel := range args[2:] {
			c.w.Bulk(channel)
			c.w.Int(int64(len(c.srv.channels[channel])))
		}
	case sub == "numpat" && len(args) == 2:
		c.w.Int(int64(len(c.srv.patterns)))
	default:
		unknownSubcommand(c, args)
	}
}
