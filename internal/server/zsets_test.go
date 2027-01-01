package server

import "testing"

func TestSortedSets(t *testing.T) {
	c := connect(t)
	c.expect("ZADD z 1 a 2 b 3 c", 3)
	c.expect("ZADD z XX CH 5 a 9 x", 1)
	c.expect("ZADD z GT 1 a", 0)
	c.expect("ZADD z NX INCR 1 a", nil)
	c.expect("ZINCRBY z 0.5 b", "2.5")
	c.expect("ZRANGE z 0 -1 WITHSCORES", array("b", "2.5", "c", "3", "a", "5"))
	c.expect("ZREVRANGE z 0 0", array("a"))
	c.expect("ZRANK z a", 2)
	c.expect("ZREVRANK z a", 0)
	c.expect("ZRANGEBYSCORE z (2.5 +inf", array("c", "a"))
	c.expect("ZRANGE z +inf 0 BYSCORE REV LIMIT 1 1", array("c"))
	c.expect("ZCOUNT z 3 5", 2)
	c.expect("ZPOPMAX z", array("a", "5"))
	c.expect("ZREMRANGEBYSCORE z -inf +inf", 2)
	c.expect("EXISTS z", 0)
	c.expect("ZSCAN z 0", array("0", array()))
	c.expectError("ZADD z x a", "ERR value is not a valid float")
	c.expectError("ZADD z NX XX 1 a", "ERR XX and NX")

	c.expect("ZADD lex 0 a 0 b 0 c", 3)
	c.expect("ZRANGEBYLEX lex (a [c", array("b", "c"))
	c.expect("ZRANGEBYLEX lex - +", array("a", "b", "c"))
}

func TestCombineSortedSets(t *testing.T) {
	c := connect(t)
	c.expect("ZADD a 1 x 2 y", 2)
	c.expect("SADD b y z", 2)
	c.expect("ZUNIONSTORE out 2 a b WEIGHTS 10 1", 3)
	c.expect("ZRANGE out 0 -1 WITHSCORES", array("z", "1", "x", "10", "y", "21"))
	c.expect("ZINTERSTORE out 2 a b AGGREGATE MAX", 1)
	c.expect("ZSCORE out y", "2")
	c.expectError("ZUNIONSTORE out 0 a", "ERR at least 1 input key")
}

func TestSortedSetsRESP3(t *testing.T) {
	c := connect(t)
	c.do("HELLO", "3")
	c.expect("ZADD z 1.5 a 2 b", 2)
	c.expect("ZSCORE z a", 1.5)
	c.expect("ZRANGE z 0 -1 WITHSCORES", array(array("a", 1.5), array("b", 2.0)))
	c.expect("ZPOPMIN z", array("a", 1.5))
	c.expect("ZPOPMIN z 1", array(array("b", 2.0)))
}
