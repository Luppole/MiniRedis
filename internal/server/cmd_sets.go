package server

import (
	"github.com/Luppole/MiniRedis/internal/dict"
)

var setCommands = []command{
	{"sadd", -3, write, sadd},
	{"srem", -3, write, srem},
	{"smembers", 2, 0, smembers},
	{"sismember", 3, 0, sismember},
	{"smismember", -3, 0, smismember},
	{"scard", 2, 0, scard},
	{"smove", 4, write, smove},
}

func sadd(c *conn, args []string) {
	members, ok := lookup[*set](c, args[1])
	if !ok {
		return
	}
	if members == nil {
		members = dict.New[struct{}]()
		c.srv.db.set(args[1], members)
	}
	added := int64(0)
	for _, member := range args[2:] {
		if members.Set(member, struct{}{}) {
			added++
		}
	}
	if added > 0 {
		c.srv.touch(args[1])
	}
	c.w.Int(added)
}

func srem(c *conn, args []string) {
	members, ok := lookup[*set](c, args[1])
	if !ok {
		return
	}
	removed := int64(0)
	for _, member := range args[2:] {
		if members.Delete(member) {
			removed++
		}
	}
	if removed > 0 {
		c.srv.shrunk(args[1], members.Len())
	}
	c.w.Int(removed)
}

func replySet(c *conn, members *set) {
	c.w.Set(members.Len())
	for member := range members.All() {
		c.w.Bulk(member)
	}
}

func smembers(c *conn, args []string) {
	if members, ok := lookup[*set](c, args[1]); ok {
		replySet(c, members)
	}
}

func sismember(c *conn, args []string) {
	if members, ok := lookup[*set](c, args[1]); ok {
		c.w.Bool(members.Has(args[2]))
	}
}

func smismember(c *conn, args []string) {
	members, ok := lookup[*set](c, args[1])
	if !ok {
		return
	}
	c.w.Array(len(args) - 2)
	for _, member := range args[2:] {
		c.w.Bool(members.Has(member))
	}
}

func scard(c *conn, args []string) {
	if members, ok := lookup[*set](c, args[1]); ok {
		c.w.Int(int64(members.Len()))
	}
}

func smove(c *conn, args []string) {
	from, to, member := args[1], args[2], args[3]
	source, ok := lookup[*set](c, from)
	if !ok {
		return
	}
	if source == nil {
		c.w.Int(0)
		return
	}
	target, ok := lookup[*set](c, to)
	if !ok {
		return
	}
	if !source.Has(member) || from == to {
		c.w.Bool(source.Has(member))
		return
	}
	source.Delete(member)
	c.srv.shrunk(from, source.Len())
	if target == nil {
		target = dict.New[struct{}]()
		c.srv.db.set(to, target)
	}
	target.Set(member, struct{}{})
	c.srv.touch(to)
	c.w.Int(1)
}
