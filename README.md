# MiniRedis

[![CI](https://github.com/Luppole/MiniRedis/actions/workflows/ci.yml/badge.svg)](https://github.com/Luppole/MiniRedis/actions/workflows/ci.yml)

An in-memory database that speaks the Redis protocol, written from scratch in Go with no dependencies. Existing Redis clients connect to it without changes.

![A recorded terminal session: redis-cli stores a sorted set in MiniRedis, a value survives kill -9, and redis-benchmark measures the speed](docs/demo.webp)

- **More than 130 commands** for strings, lists, hashes, sets and sorted sets, with expiry, transactions, pub/sub and blocking queues.
- **Tested against the real thing.** Random commands go to MiniRedis and to a Redis server, and every reply has to match. It passes with Redis 7.0 and 8.0.
- **Data survives crashes.** Changes go to an append-only file, which a real Redis server can load too.
- **Fast.** It keeps up with Redis on most commands. Sorted sets are the exception. See the [benchmarks](#benchmarks).

## Run it

Download the program for Linux, macOS or Windows from the [latest release](https://github.com/Luppole/MiniRedis/releases/latest), or install it with Go 1.27 or later:

```sh
go install github.com/Luppole/MiniRedis/cmd/miniredis@latest
miniredis
```

Then connect with `redis-cli` or any Redis library:

```python
import redis

r = redis.Redis(decode_responses=True)
r.set("greeting", "hello", ex=60)
print(r.get("greeting"))
```

| Option | Default | Meaning |
| --- | --- | --- |
| `-addr` | `127.0.0.1:6379` | Address to listen on |
| `-aof` | `appendonly.aof` | File to save the data in, or `""` to keep it in memory only |
| `-fsync` | `everysec` | When to sync the file to the disk: `always`, `everysec` or `no` |
| `-password` | `$MINIREDIS_PASSWORD` | Password that clients need |
| `-maxclients` | `10000` | How many clients can connect at once |

## Commands

| Group | Commands |
| --- | --- |
| Keys | `DEL` `UNLINK` `EXISTS` `TOUCH` `TYPE` `KEYS` `SCAN` `RANDOMKEY` `RENAME` `RENAMENX` `COPY` `EXPIRE` `PEXPIRE` `EXPIREAT` `PEXPIREAT` `PERSIST` `TTL` `PTTL` `EXPIRETIME` `PEXPIRETIME` |
| Strings | `GET` `SET` `SETNX` `SETEX` `PSETEX` `GETSET` `GETDEL` `GETEX` `MGET` `MSET` `MSETNX` `APPEND` `STRLEN` `GETRANGE` `SUBSTR` `SETRANGE` `INCR` `DECR` `INCRBY` `DECRBY` `INCRBYFLOAT` |
| Lists | `LPUSH` `RPUSH` `LPUSHX` `RPUSHX` `LPOP` `RPOP` `LLEN` `LRANGE` `LINDEX` `LSET` `LINSERT` `LREM` `LTRIM` `LMOVE` `RPOPLPUSH` |
| Blocking | `BLPOP` `BRPOP` |
| Hashes | `HSET` `HMSET` `HSETNX` `HGET` `HMGET` `HGETALL` `HKEYS` `HVALS` `HLEN` `HEXISTS` `HSTRLEN` `HDEL` `HINCRBY` `HINCRBYFLOAT` `HSCAN` |
| Sets | `SADD` `SREM` `SMEMBERS` `SISMEMBER` `SMISMEMBER` `SCARD` `SMOVE` `SPOP` `SRANDMEMBER` `SINTER` `SUNION` `SDIFF` `SINTERSTORE` `SUNIONSTORE` `SDIFFSTORE` `SINTERCARD` `SSCAN` |
| Sorted sets | `ZADD` `ZINCRBY` `ZREM` `ZSCORE` `ZMSCORE` `ZCARD` `ZRANK` `ZREVRANK` `ZCOUNT` `ZLEXCOUNT` `ZRANGE` `ZREVRANGE` `ZRANGEBYSCORE` `ZREVRANGEBYSCORE` `ZRANGEBYLEX` `ZREVRANGEBYLEX` `ZREMRANGEBYRANK` `ZREMRANGEBYSCORE` `ZREMRANGEBYLEX` `ZPOPMIN` `ZPOPMAX` `ZUNIONSTORE` `ZINTERSTORE` `ZSCAN` |
| Transactions | `MULTI` `EXEC` `DISCARD` `WATCH` `UNWATCH` |
| Pub/sub | `SUBSCRIBE` `PSUBSCRIBE` `UNSUBSCRIBE` `PUNSUBSCRIBE` `PUBLISH` `PUBSUB` |
| Connection | `PING` `ECHO` `AUTH` `HELLO` `SELECT` `CLIENT` `RESET` `QUIT` |
| Server | `DBSIZE` `FLUSHDB` `FLUSHALL` `TIME` `INFO` `CONFIG` `COMMAND` `BGREWRITEAOF` |

## How it works

```mermaid
flowchart LR
    A[Client] <--> B[Goroutine<br>parse and reply]
    C[Client] <--> D[Goroutine<br>parse and reply]
    B --> E{{Lock}}
    D --> E
    E --> F[Keyspace]
    E --> G[Log buffer]
    G -- group commit --> H[(Append-only file)]
```

Every client has a goroutine that parses its commands and sends its replies, so that work uses all cores. The commands themselves run one at a time under a single lock. This makes each of them atomic, as in Redis, and a transaction only has to keep the lock until it is done.

These are the parts I found most interesting:

- **Scanning a table that changes.** `SCAN` must return every key that stays in the database, although the server remembers nothing between calls and other clients add and delete keys meanwhile. [`dict`](internal/dict/dict.go) solves this with a map that points into a dense slice, which is scanned from the end to the start. Filling a gap with the last entry can then only make a key appear twice, never get lost.
- **Ranks in a skip list.** Every link in the [`skiplist`](internal/skiplist/skiplist.go) knows how many members it skips, so `ZRANK` and `ZCOUNT` take logarithmic time.
- **Group commit.** A reply is sent only after its command is in the file. When many clients wait for the disk, the [`aof`](internal/aof/aof.go) package writes all of their commands with one sync.
- **Crash recovery.** A crash can cut the file off in the middle of a command or a transaction. A test cuts it after every possible byte and checks that the server recovers exactly the complete part.
- **Logging results, not chance.** `SPOP` is logged as `SREM` with the members it picked, and `EXPIRE` as a point in time, so loading the file always gives the same data.

## Benchmarks

Requests per second with 50 clients, measured by `redis-benchmark` on a cloud machine with 4 cores. Both servers only kept data in memory. Each number is the median of 3 rounds.

| Command | MiniRedis | Redis 7.0 | MiniRedis, pipeline of 16 | Redis 7.0, pipeline of 16 |
| --- | ---: | ---: | ---: | ---: |
| `SET` | 102,145 | 98,039 | 894,454 | 737,463 |
| `GET` | 103,627 | 88,496 | 810,373 | 814,332 |
| `INCR` | 102,459 | 93,809 | 782,473 | 791,139 |
| `LPUSH` | 104,932 | 90,253 | 1,108,648 | 1,054,852 |
| `HSET` | 103,627 | 97,466 | 902,527 | 673,854 |
| `ZADD` | 77,220 | 108,225 | 102,208 | 241,080 |

Redis does this with a single thread, while MiniRedis spreads the network work over all cores, so this is not a comparison of efficiency. `ZADD` spends its time in the sorted set itself, where more cores do not help. The benchmark client uses one thread, and probably limits the results without a pipeline.

Run `scripts/benchmark.py` to measure it on your machine.

## Limits

- There is one database, and no replication, clustering, Lua scripts, streams or eviction.
- Compacting the file pauses the server while it copies the data, for about 0.4 seconds with a million small keys. Redis avoids this with `fork`, which Go programs cannot use.
- A few corner cases are left out of the comparison, because Redis itself is not consistent in them. An example is `ZINTERSTORE` with a weight of zero and an infinite score. The [test](internal/server/compat_test.go) explains each one.
- `INCRBYFLOAT` calculates with 64 bits, and Redis with 80, so the last digits can differ.

## Tests

```sh
go test -race ./...                # compares with Redis if redis-server is installed
cd test/clients && go test ./...   # uses the go-redis client library
```

## License

[MIT](LICENSE)
