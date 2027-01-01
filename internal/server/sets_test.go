package server

import (
	"testing"
)

func TestRandomMembers(t *testing.T) {
	c := connect(t)
	c.expect("SADD s a b c d e", 5)
	distinct := func(reply any) int {
		seen := make(map[any]bool)
		for _, member := range reply.([]any) {
			seen[member] = true
		}
		return len(seen)
	}
	if n := distinct(c.do("SRANDMEMBER", "s", "3")); n != 3 {
		t.Errorf("SRANDMEMBER 3 returned %d members", n)
	}
	if n := len(c.do("SRANDMEMBER", "s", "-20").([]any)); n != 20 {
		t.Errorf("SRANDMEMBER -20 returned %d members", n)
	}
	c.expectError("SRANDMEMBER s -9223372036854775808", "ERR value is out of range")
	if n := distinct(c.do("SPOP", "s", "2")); n != 2 {
		t.Errorf("SPOP 2 returned %d members", n)
	}
	c.expect("SCARD s", 3)
	c.do("SPOP", "s", "10")
	c.expect("EXISTS s", 0)
	c.expect("RANDOMKEY", nil)
}

func TestSets(t *testing.T) {
	c := connect(t)
	c.expect("SADD a x y x", 2)
	c.expect("SADD b y z", 2)
	c.expect("SINTER a b", array("y"))
	c.expect("SDIFF a b", array("x"))
	c.expect("SUNIONSTORE c a b", 3)
	c.expect("SINTERCARD 2 a b LIMIT 5", 1)
	c.expect("SMISMEMBER a x z", array(1, 0))
	c.expect("SMOVE a b x", 1)
	c.expect("SMEMBERS a", array("y"))
	c.expect("SINTERSTORE c a missing", 0)
	c.expect("EXISTS c", 0)
	c.expect("SREM a y", 1)
	c.expect("EXISTS a", 0)
}

func TestSetScan(t *testing.T) {
	c := connect(t)
	c.expect("SADD set a b c", 3)
	c.expect("SET string x", "OK")
	c.expect("SCAN 0 TYPE set", array("0", array("set")))
	c.expect("SSCAN set 0 MATCH b", array("0", array("b")))
}
