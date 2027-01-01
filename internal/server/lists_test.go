package server

import "testing"

func TestLists(t *testing.T) {
	c := connect(t)
	c.expect("RPUSH l b c", 2)
	c.expect("LPUSH l a", 3)
	c.expect("LRANGE l 0 -1", array("a", "b", "c"))
	c.expect("LRANGE l -2 100", array("b", "c"))
	c.expect("LRANGE l 2 1", array())
	c.expect("LINDEX l -1", "c")
	c.expect("LINSERT l BEFORE b x", 4)
	c.expect("LSET l 0 b", "OK")
	c.expect("LREM l -1 b", 1)
	c.expect("LRANGE l 0 -1", array("b", "x", "c"))
	c.expect("LMOVE l m LEFT RIGHT", "b")
	c.expect("LTRIM l 1 -1", "OK")
	c.expect("LPOP l 5", array("c"))
	c.expect("EXISTS l", 0)
	c.expect("RPOP l", nil)
	c.expect("LPUSHX l a", 0)
	c.expectError("LSET l 0 a", "ERR no such key")
	c.expectError("LPOP m -1", "ERR value is out of range")
	c.expectError("GET m", "WRONGTYPE")
	c.expect("SET m now-a-string", "OK")
	c.expectError("LPUSH m x", "WRONGTYPE")
}
