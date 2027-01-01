package server

import (
	"math"
	"strconv"
	"time"

	"github.com/Luppole/MiniRedis/internal/deque"
	"github.com/Luppole/MiniRedis/internal/dict"
)

// A value is one of string, *list, *hash, *set or *zset. Collections are never
// empty: removing the last element removes the key.
type (
	list = deque.Deque[string]
	hash = dict.Dict[string]
	set  = dict.Dict[struct{}]
)

// keyspace maps keys to values and knows when they expire. Times are in
// milliseconds since 1970.
//
// An expired key is removed when it is next used, or by expireSome.
type keyspace struct {
	values  *dict.Dict[any]
	expires *dict.Dict[int64]
	now     int64

	// keepExpired is set while the log is loaded. The log says explicitly when
	// a key was removed, and the commands before that still saw it.
	keepExpired bool
	onExpire    func(key string)
}

func newKeyspace(onExpire func(string)) *keyspace {
	k := &keyspace{onExpire: onExpire}
	k.clear()
	k.updateClock()
	return k
}

func (k *keyspace) clear() {
	k.values = dict.New[any]()
	k.expires = dict.New[int64]()
}

// updateClock sets the time that is used until the next call. It is fixed while
// a command runs, so a key cannot expire halfway through.
func (k *keyspace) updateClock() { k.now = time.Now().UnixMilli() }

// get returns the value of a key, or nil.
func (k *keyspace) get(key string) any {
	if k.expires.Len() > 0 && k.expireIfDue(key) {
		return nil
	}
	value, _ := k.values.Get(key)
	return value
}

func (k *keyspace) expireIfDue(key string) bool {
	at, ok := k.expires.Get(key)
	if !ok || at > k.now || k.keepExpired {
		return false
	}
	k.delete(key)
	k.onExpire(key)
	return true
}

// set stores a value and leaves the expiry as it is.
func (k *keyspace) set(key string, value any) { k.values.Set(key, value) }

func (k *keyspace) delete(key string) bool {
	k.expires.Delete(key)
	return k.values.Delete(key)
}

// expireSome removes expired keys from a random sample of those with an expiry.
// It reports whether so many had expired that another round is worthwhile.
func (k *keyspace) expireSome() bool {
	const sample = 200
	expired := 0
	for range min(sample, k.expires.Len()) {
		if k.expires.Len() == 0 {
			break
		}
		key, _ := k.expires.Random()
		if k.expireIfDue(key) {
			expired++
		}
	}
	return expired > sample/4
}

// typeName returns the name of a value's type, as the TYPE command reports it.
func typeName(value any) string {
	switch value.(type) {
	case nil:
		return "none"
	case string:
		return "string"
	case *list:
		return "list"
	case *hash:
		return "hash"
	case *set:
		return "set"
	case *zset:
		return "zset"
	}
	panic("unknown type of value")
}

// lookup returns the collection stored at a key, or nil if there is none. If
// the key holds something else, it replies with an error and ok is false.
func lookup[T *list | *hash | *set | *zset](c *conn, key string) (value T, ok bool) {
	switch v := c.srv.db.get(key).(type) {
	case nil:
		return nil, true
	case T:
		return v, true
	}
	c.w.Error(errWrongType)
	return nil, false
}

// lookupString returns the string stored at a key. Like lookup, it replies with
// an error if the key holds something else.
func lookupString(c *conn, key string) (value string, exists, ok bool) {
	switch v := c.srv.db.get(key).(type) {
	case nil:
		return "", false, true
	case string:
		return v, true, true
	}
	c.w.Error(errWrongType)
	return "", false, false
}

// shrunk records that elements were removed from a collection, and removes the
// key if none are left.
func (s *Server) shrunk(key string, remaining int) {
	if remaining == 0 {
		s.db.delete(key)
	}
	s.touch(key)
}

// expiryTime converts an argument to milliseconds since 1970. The unit is in
// milliseconds. The argument counts from now, or from 1970 if it is absolute.
func (c *conn) expiryTime(n, unit int64, absolute bool) (int64, bool) {
	if n > math.MaxInt64/unit || n < math.MinInt64/unit {
		return 0, false
	}
	n *= unit
	if absolute {
		return n, true
	}
	return addInt(n, c.srv.db.now)
}

// setExpiry makes an existing key expire, and logs the time at which it does.
func (s *Server) setExpiry(key string, at int64) {
	if at <= s.db.now && !s.loading {
		s.db.delete(key)
		s.logInstead("DEL", key)
	} else {
		s.db.expires.Set(key, at)
		s.logInstead("PEXPIREAT", key, strconv.FormatInt(at, 10))
	}
	s.touch(key)
}
