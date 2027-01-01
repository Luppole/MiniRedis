package server

import (
	"github.com/Luppole/MiniRedis/internal/glob"
)

var keyCommands = []command{
	{"del", -2, write, del},
	{"unlink", -2, write, del},
	{"exists", -2, 0, exists},
	{"touch", -2, 0, exists},
	{"type", 2, 0, func(c *conn, args []string) { c.w.Simple(typeName(c.srv.db.get(args[1]))) }},
	{"keys", 2, 0, keys},
	{"scan", -2, 0, scan},
	{"randomkey", 1, 0, randomKey},
}

func del(c *conn, args []string) {
	deleted := int64(0)
	for _, key := range args[1:] {
		if c.srv.db.get(key) != nil {
			c.srv.db.delete(key)
			c.srv.touch(key)
			deleted++
		}
	}
	c.w.Int(deleted)
}

func exists(c *conn, args []string) {
	found := int64(0)
	for _, key := range args[1:] {
		if c.srv.db.get(key) != nil {
			found++
		}
	}
	c.w.Int(found)
}

func keys(c *conn, args []string) {
	var found []string
	for _, key := range c.srv.db.values.Keys() {
		if glob.Match(args[1], key) && c.srv.db.get(key) != nil {
			found = append(found, key)
		}
	}
	c.w.Bulks(found)
}

func scan(c *conn, args []string) {
	options, ok := parseScan(c, args[1], args[2:])
	if !ok {
		return
	}
	var visited []string
	next := c.srv.db.values.Scan(options.cursor, options.count, func(key string, _ any) {
		visited = append(visited, key)
	})
	// Looking at a key can remove it, so that has to wait until the scan is over.
	var found []string
	for _, key := range visited {
		if !glob.Match(options.pattern, key) {
			continue
		}
		value := c.srv.db.get(key)
		if value != nil && (options.typeName == "" || options.typeName == typeName(value)) {
			found = append(found, key)
		}
	}
	replyScan(c, next, found)
}

func randomKey(c *conn, _ []string) {
	db := c.srv.db
	for db.values.Len() > 0 {
		if key, _ := db.values.Random(); db.get(key) != nil {
			c.w.Bulk(key)
			return
		}
	}
	c.w.Null()
}
