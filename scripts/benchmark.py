#!/usr/bin/env python3
"""Compare the speed of MiniRedis and Redis with redis-benchmark.

Needs Go and the redis-server and redis-benchmark programs. Prints a Markdown
table of requests per second, each the median of several rounds. The servers
take turns, so that a busy moment on the machine does not hit only one of them.
"""

import csv
import statistics
import subprocess
import tempfile
import time

COMMANDS = ["SET", "GET", "INCR", "LPUSH", "HSET", "ZADD"]
SERVERS = {"MiniRedis": 7401, "Redis": 7402}
ROUNDS = 3


def measure(port, pipeline, requests):
    out = subprocess.run(
        ["redis-benchmark", "-p", str(port), "-t", ",".join(COMMANDS).lower(),
         "-n", str(requests), "-c", "50", "-r", "100000", "-P", str(pipeline), "--csv"],
        check=True, capture_output=True, text=True).stdout
    return {row["test"]: float(row["rps"]) for row in csv.DictReader(out.splitlines())}


def main():
    with tempfile.TemporaryDirectory() as tmp:
        subprocess.run(["go", "build", "-o", f"{tmp}/miniredis", "./cmd/miniredis"], check=True)
        quiet = {"stdout": subprocess.DEVNULL, "stderr": subprocess.DEVNULL, "cwd": tmp}
        servers = [
            subprocess.Popen([f"{tmp}/miniredis", "-addr", "127.0.0.1:7401", "-aof", ""], **quiet),
            subprocess.Popen(["redis-server", "--port", "7402", "--save", ""], **quiet),
        ]
        try:
            time.sleep(1)
            for pipeline, requests in (1, 100_000), (16, 500_000):
                runs = {name: [] for name in SERVERS}
                for _ in range(ROUNDS):
                    for name, port in SERVERS.items():
                        runs[name].append(measure(port, pipeline, requests))
                print(f"\nPipeline of {pipeline}\n\n| Command | MiniRedis | Redis | Ratio |\n| --- | ---: | ---: | ---: |")
                for command in COMMANDS:
                    ours, theirs = (statistics.median(r[command] for r in runs[name]) for name in SERVERS)
                    print(f"| {command} | {ours:,.0f} | {theirs:,.0f} | {ours / theirs:.2f} |")
        finally:
            for server in servers:
                server.terminate()
                server.wait()


if __name__ == "__main__":
    main()
