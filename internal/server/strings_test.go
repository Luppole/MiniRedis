package server

import "testing"

func TestStrings(t *testing.T) {
	c := connect(t)
	c.expect("SET a 1", "OK")
	c.expect("SET a 2 NX", nil)
	c.expect("SET b 2 XX", nil)
	c.expect("SET a 2 GET", "1")
	c.expect("APPEND a 34", 3)
	c.expect("GETRANGE a -2 -1", "34")
	c.expect("SETRANGE a 1 xx", 3)
	c.expect("GETDEL a", "2xx")
	c.expect("STRLEN a", 0)
	c.expect("MSET a 1 b 2", "OK")
	c.expect("MSETNX b 3 c 3", 0)
	c.expect("MGET a b c", array("1", "2", nil))
	c.expectError("MSET a", "ERR wrong number of arguments")
}

func TestCounters(t *testing.T) {
	c := connect(t)
	c.expect("INCR n", 1)
	c.expect("INCRBY n 9", 10)
	c.expect("DECRBY n 15", -5)
	c.expect("INCRBYFLOAT n 0.5", "-4.5")
	c.expectError("INCR n", "ERR value is not an integer")
	c.expect("SET n 9223372036854775807", "OK")
	c.expectError("INCR n", "ERR increment or decrement would overflow")
	c.expect("GET n", "9223372036854775807")
	c.expect("SET n 007", "OK")
	c.expectError("INCR n", "ERR value is not an integer")
}

func TestKeepTTL(t *testing.T) {
	c := connect(t)
	c.expect("SETEX a 100 1", "OK")
	c.expect("INCR a", 2)
	c.expect("SET a 3 KEEPTTL", "OK")
	c.expect("TTL a", 100)
	c.expect("GETEX a PERSIST", "3")
	c.expect("TTL a", -1)
}
