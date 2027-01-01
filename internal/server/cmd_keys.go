package server

var keyCommands = []command{
	{"del", -2, write, del},
	{"unlink", -2, write, del},
	{"exists", -2, 0, exists},
	{"touch", -2, 0, exists},
	{"type", 2, 0, func(c *conn, args []string) { c.w.Simple(typeName(c.srv.db.get(args[1]))) }},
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
