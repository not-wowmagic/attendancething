"""Local smoke load: run while the server is active; it never sends attendance credentials."""
from __future__ import annotations

import argparse
import concurrent.futures
import time
import urllib.request


def fetch(url: str) -> float:
    start = time.perf_counter()
    with urllib.request.urlopen(url, timeout=5) as response:
        if response.status != 200:
            raise RuntimeError(response.status)
    return time.perf_counter() - start


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--url", default="http://127.0.0.1:8000/health")
    parser.add_argument("--requests", type=int, default=1000)
    parser.add_argument("--workers", type=int, default=50)
    args = parser.parse_args()
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
        durations = list(pool.map(fetch, [args.url] * args.requests))
    durations.sort()
    print(f"requests={len(durations)} p50={durations[len(durations)//2]*1000:.1f}ms p95={durations[int(len(durations)*.95)-1]*1000:.1f}ms max={max(durations)*1000:.1f}ms")


if __name__ == "__main__":
    main()

