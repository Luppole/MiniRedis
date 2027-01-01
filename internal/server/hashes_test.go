package server

import "testing"

func TestHashes(t *testing.T) {
	c := connect(t)
	c.expect("HSET h a 1 b 2", 2)
	c.expect("HSET h a 3", 0)
	c.expect("HSETNX h a 4", 0)
	c.expect("HGET h a", "3")
	c.expect("HMGET h a x b", array("3", nil, "2"))
	c.expect("HGETALL h", array("a", "3", "b", "2"))
	c.expect("HINCRBY h a 2", 5)
	c.expect("HINCRBYFLOAT h a 0.5", "5.5")
	c.expectError("HINCRBY h a 1", "ERR hash value is not an integer")
	c.expect("HEXISTS h a", 1)
	c.expect("HSTRLEN h a", 3)
	c.expect("HDEL h a b x", 2)
	c.expect("EXISTS h", 0)
	c.expect("HSCAN h 0", array("0", array()))
	c.expectError("HSET h a", "ERR wrong number of arguments for 'hset' command")
}

func TestHashesRESP3(t *testing.T) {
	c := connect(t)
	c.do("HELLO", "3")
	c.expect("HSET h a 1", 1)
	c.expect("HGETALL h", map[string]any{"a": "1"})
	c.expect("HGET h b", nil)
}
