package server

import (
	"fmt"
	"strconv"
	"strings"
)

// command describes one command of the protocol.
type command struct {
	name string

	// arity is the number of arguments including the name. If it is negative,
	// it is the minimum.
	arity int
	flags flags
	run   func(c *conn, args []string)
}

type flags uint

const (
	beforeAuth flags = 1 << iota // allowed without a password
)

func (cmd *command) has(f flags) bool { return cmd.flags&f != 0 }

func (cmd *command) validArity(n int) bool {
	if cmd.arity < 0 {
		return n >= -cmd.arity
	}
	return n == cmd.arity
}

// commands is filled by init, because some commands refer to the table.
var commands = make(map[string]*command)

func init() {
	for _, group := range [][]command{
		connectionCommands,
	} {
		for _, cmd := range group {
			commands[cmd.name] = &cmd
			commands[strings.ToUpper(cmd.name)] = &cmd
		}
	}
}

// lookupCommand finds a command in any case. Clients nearly always send all
// upper or all lower case, which needs no conversion.
func lookupCommand(name string) *command {
	if cmd := commands[name]; cmd != nil {
		return cmd
	}
	return commands[strings.ToLower(name)]
}

const (
	errNoAuth     = "NOAUTH Authentication required."
	errSyntax     = "ERR syntax error"
	errNotInteger = "ERR value is not an integer or out of range"
)

func unknownCommand(args []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ERR unknown command '%s', with args beginning with: ", clean(args[0]))
	for _, arg := range args[1:min(len(args), 4)] {
		fmt.Fprintf(&b, "'%s' ", clean(arg))
	}
	return b.String()
}

// clean makes text from a client safe to put in an error, which is one line.
func clean(s string) string {
	if len(s) > 128 {
		s = s[:128]
	}
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return ' '
		}
		return r
	}, s)
}

func unknownSubcommand(c *conn, args []string) {
	c.w.Error(fmt.Sprintf("ERR unknown subcommand or wrong number of arguments for '%s'. Try %s HELP.",
		clean(args[1]), strings.ToUpper(args[0])))
}

// parseInt accepts only the canonical form of an integer, as Redis does. Text
// such as "+1" or "007" has to remain a string.
func parseInt(s string) (int64, bool) {
	digits := strings.TrimPrefix(s, "-")
	if digits == "" || digits[0] == '+' || digits[0] == '-' || digits[0] == '0' && s != "0" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// intArg parses an integer argument and replies with an error if it is not one.
func intArg(c *conn, s string) (int64, bool) {
	n, ok := parseInt(s)
	if !ok {
		c.w.Error(errNotInteger)
	}
	return n, ok
}
