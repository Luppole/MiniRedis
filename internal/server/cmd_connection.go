package server

import (
	"crypto/subtle"
	"fmt"
	"strings"
)

var connectionCommands = []command{
	{"ping", -1, whileSubscribed, ping},
	{"echo", 2, 0, func(c *conn, args []string) { c.w.Bulk(args[1]) }},
	{"auth", -2, beforeAuth, auth},
	{"hello", -1, beforeAuth, hello},
	{"select", 2, 0, selectDB},
	{"client", -2, 0, client},
	{"reset", 1, beforeAuth | whileSubscribed | controlsMulti, reset},
	{"quit", -1, beforeAuth | whileSubscribed | controlsMulti, quit},
}

func ping(c *conn, args []string) {
	if len(args) > 2 {
		c.w.Error("ERR wrong number of arguments for 'ping' command")
		return
	}
	message := strings.Join(args[1:], "")
	switch {
	case c.subscriptions() > 0 && !c.w.RESP3:
		// The client expects every reply to look like a message now.
		c.w.Bulks([]string{"pong", message})
	case len(args) == 2:
		c.w.Bulk(message)
	default:
		c.w.Simple("PONG")
	}
}

// checkPassword compares in constant time, so that timing reveals nothing about
// the password. The only user is called default.
func (s *Server) checkPassword(user, password string) bool {
	same := subtle.ConstantTimeCompare([]byte(password), []byte(s.cfg.Password)) == 1
	return user == "default" && (same || s.cfg.Password == "")
}

const errWrongPass = "WRONGPASS invalid username-password pair or user is disabled."

func auth(c *conn, args []string) {
	user, password := "default", args[len(args)-1]
	switch len(args) {
	case 2:
		if c.srv.cfg.Password == "" {
			c.w.Error("ERR AUTH <password> called without any password configured for the default user. Are you sure your configuration is correct?")
			return
		}
	case 3:
		user = args[1]
	default:
		c.w.Error(errSyntax)
		return
	}
	if !c.srv.checkPassword(user, password) {
		c.w.Error(errWrongPass)
		return
	}
	c.setAuthenticated()
	c.w.Simple("OK")
}

// hello selects the protocol version, and can log in and name the client in the
// same round trip.
func hello(c *conn, args []string) {
	resp3 := c.w.RESP3
	if len(args) > 1 {
		version, ok := parseInt(args[1])
		if !ok {
			c.w.Error("ERR Protocol version is not an integer or out of range")
			return
		}
		if version != 2 && version != 3 {
			c.w.Error("NOPROTO unsupported protocol version")
			return
		}
		resp3 = version == 3
	}
	name := c.name
	loggedIn := c.authenticated
	for i := 2; i < len(args); {
		switch option := strings.ToLower(args[i]); {
		case option == "auth" && i+2 < len(args):
			if !c.srv.checkPassword(args[i+1], args[i+2]) {
				c.w.Error(errWrongPass)
				return
			}
			loggedIn = true
			i += 3
		case option == "setname" && i+1 < len(args):
			name = args[i+1]
			i += 2
		default:
			c.w.Error("ERR Syntax error in HELLO option '" + clean(args[i]) + "'")
			return
		}
	}
	if !loggedIn {
		c.w.Error("NOAUTH HELLO must be called with the client already authenticated, otherwise the HELLO <proto> AUTH <user> <pass> option can be used to authenticate the client and select the RESP protocol version at the same time")
		return
	}
	if !c.setName(name) {
		return
	}
	if !c.authenticated {
		c.setAuthenticated()
	}
	c.w.RESP3 = resp3

	c.w.Map(7)
	c.w.Bulk("server")
	c.w.Bulk("redis")
	c.w.Bulk("version")
	c.w.Bulk(compatVersion)
	c.w.Bulk("proto")
	c.w.Int(c.protocol())
	c.w.Bulk("id")
	c.w.Int(c.id)
	c.w.Bulk("mode")
	c.w.Bulk("standalone")
	c.w.Bulk("role")
	c.w.Bulk("master")
	c.w.Bulk("modules")
	c.w.Array(0)
}

func (c *conn) protocol() int64 {
	if c.w.RESP3 {
		return 3
	}
	return 2
}

func selectDB(c *conn, args []string) {
	n, ok := intArg(c, args[1])
	if !ok {
		return
	}
	if n != 0 {
		c.w.Error("ERR DB index is out of range")
		return
	}
	c.w.Simple("OK")
}

func client(c *conn, args []string) {
	switch sub := strings.ToLower(args[1]); {
	case sub == "id" && len(args) == 2:
		c.w.Int(c.id)
	case sub == "getname" && len(args) == 2:
		if c.name == "" {
			c.w.Null()
		} else {
			c.w.Bulk(c.name)
		}
	case sub == "setname" && len(args) == 3:
		if c.setName(args[2]) {
			c.w.Simple("OK")
		}
	case sub == "setinfo" && len(args) == 4:
		c.w.Simple("OK") // the name and version of a library, which nothing uses
	case sub == "list" && len(args) == 2:
		var b strings.Builder
		for other := range c.srv.conns {
			fmt.Fprintf(&b, "id=%d addr=%s name=%s sub=%d psub=%d multi=%d resp=%d\n",
				other.id, other.net.RemoteAddr(), other.name,
				len(other.channels), len(other.patterns), other.multi.length(), other.protocol())
		}
		c.w.Bulk(b.String())
	default:
		unknownSubcommand(c, args)
	}
}

// setName names the connection for CLIENT LIST, where names with spaces or
// newlines would be confusing.
func (c *conn) setName(name string) bool {
	for i := range len(name) {
		if name[i] < '!' || name[i] > '~' {
			c.w.Error("ERR Client names cannot contain spaces, newlines or special characters.")
			return false
		}
	}
	c.name = name
	return true
}

// reset returns the connection to the state of a new one.
func reset(c *conn, _ []string) {
	c.srv.unwatch(c)
	c.srv.unsubscribeAll(c)
	c.multi = multiState{}
	c.name = ""
	c.authenticated = c.srv.cfg.Password == ""
	c.w.RESP3 = false
	c.w.Simple("RESET")
}

func quit(c *conn, _ []string) {
	c.quit = true
	c.w.Simple("OK")
}
