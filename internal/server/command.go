package server

import (
	"fmt"
	"math"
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
	write           flags = 1 << iota // can change the data
	beforeAuth                        // allowed without a password
	whileSubscribed                   // allowed in a RESP2 connection with subscriptions
	controlsMulti                     // runs at once inside a transaction
	noMulti                           // not allowed inside a transaction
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
		serverCommands,
		keyCommands,
		stringCommands,
		listCommands,
		hashCommands,
		setCommands,
		zsetCommands,
		blockingCommands,
		transactionCommands,
		pubsubCommands,
		persistenceCommands,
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
	errWrongType  = "WRONGTYPE Operation against a key holding the wrong kind of value"
	errNoAuth     = "NOAUTH Authentication required."
	errSyntax     = "ERR syntax error"
	errNotInteger = "ERR value is not an integer or out of range"
	errNotFloat   = "ERR value is not a valid float"
	errOverflow   = "ERR increment or decrement would overflow"
	errNaN        = "ERR increment would produce NaN or Infinity"
	errNoSuchKey  = "ERR no such key"
	errTooLong    = "ERR string exceeds maximum allowed size (proto-max-bulk-len)"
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

func parseFloat(s string) (float64, bool) {
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil && !math.IsNaN(f)
}

// intArg parses an integer argument and replies with an error if it is not one.
func intArg(c *conn, s string) (int64, bool) {
	n, ok := parseInt(s)
	if !ok {
		c.w.Error(errNotInteger)
	}
	return n, ok
}

// floatArg is intArg for floating point numbers.
func floatArg(c *conn, s string) (float64, bool) {
	f, ok := parseFloat(s)
	if !ok {
		c.w.Error(errNotFloat)
	}
	return f, ok
}

// addInt adds two integers and reports whether the result fits.
func addInt(a, b int64) (int64, bool) {
	sum := a + b
	return sum, (sum > a) == (b > 0)
}

// span converts a start and a stop that may be negative, which count from the
// end, to the half-open range [from, to) of a sequence with n elements.
func span(start, stop int64, n int) (from, to int) {
	size := int64(n)
	if start < 0 {
		start = max(start+size, 0)
	}
	if stop < 0 {
		stop += size
	}
	stop = min(stop, size-1)
	if start > stop {
		return 0, 0
	}
	return int(start), int(stop) + 1
}

// scanOptions are the arguments that SCAN, HSCAN, SSCAN and ZSCAN share.
type scanOptions struct {
	cursor   uint64
	count    int
	pattern  string
	typeName string
}

func parseScan(c *conn, cursor string, options []string) (o scanOptions, ok bool) {
	o = scanOptions{count: 10, pattern: "*"}
	var err error
	if o.cursor, err = strconv.ParseUint(cursor, 10, 64); err != nil {
		c.w.Error("ERR invalid cursor")
		return o, false
	}
	if len(options)%2 != 0 {
		c.w.Error(errSyntax)
		return o, false
	}
	for i := 0; i < len(options); i += 2 {
		value := options[i+1]
		switch strings.ToLower(options[i]) {
		case "match":
			o.pattern = value
		case "count":
			n, ok := intArg(c, value)
			if !ok {
				return o, false
			}
			if n < 1 {
				c.w.Error(errSyntax)
				return o, false
			}
			o.count = int(n)
		case "type":
			o.typeName = strings.ToLower(value)
		default:
			c.w.Error(errSyntax)
			return o, false
		}
	}
	return o, true
}

func replyScan(c *conn, cursor uint64, items []string) {
	c.w.Array(2)
	c.w.Bulk(strconv.FormatUint(cursor, 10))
	c.w.Bulks(items)
}
