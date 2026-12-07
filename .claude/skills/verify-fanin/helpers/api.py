#!/usr/bin/env python3
"""Call the run's own fanind: api.py [--token T] [--body JSON] [--ready SECONDS] METHOD PATH; prints the body, exit 1 on an error."""
import argparse
import os
import sys
import time
import urllib.error
import urllib.request

RETRY_DELAY_S = 0.2

p = argparse.ArgumentParser()
p.add_argument("--token")
p.add_argument("--body")
p.add_argument("--ready", type=float, default=0, help="retry refused connections for this many seconds")
p.add_argument("method")
p.add_argument("path")
a = p.parse_args()

url = os.environ["FANIN_URL"] + a.path
headers = {"Authorization": "Bearer " + a.token} if a.token else {}
deadline = time.monotonic() + a.ready
while True:
    req = urllib.request.Request(url, data=a.body.encode() if a.body else None, headers=headers, method=a.method)
    try:
        with urllib.request.urlopen(req) as resp:
            sys.stdout.write(resp.read().decode())
            sys.exit(0)
    except urllib.error.HTTPError as err:
        sys.stderr.write("%s %s: %d %s\n" % (a.method, a.path, err.code, err.read().decode()))
        sys.exit(1)
    except urllib.error.URLError as err:
        if time.monotonic() >= deadline:
            sys.stderr.write("%s %s: %s\n" % (a.method, a.path, err.reason))
            sys.exit(1)
        time.sleep(RETRY_DELAY_S)
