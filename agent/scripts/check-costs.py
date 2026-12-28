#!/usr/bin/env python3
"""Compares what the server counted (the Costs page, DESIGN section 121) with what Cloudflare reports for the same days.

Run by whoever owns the Cloudflare account, with their own login. It only reads: one SELECT on the database through
wrangler and queries to Cloudflare's GraphQL Analytics API.

    CLOUDFLARE_ACCOUNT_ID=<id> python3 -I agent/scripts/check-costs.py [--days 7] [--to 2027-01-31]

The token is CLOUDFLARE_API_TOKEN (Account Analytics: read) or else the one `wrangler auth token` gives; it is never
printed. Only whole UTC days are compared, by default the last seven before today; give --days so that none lies before the day
counting started (the Costs page names it). `--self-test` needs no login.
"""
import argparse
import datetime as dt
import json
import os
import pathlib
import re
import subprocess
import sys
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[2]
WORKER = ROOT / "worker"
API = "https://api.cloudflare.com/client/v4/graphql"
TOLERANCE = 0.10
# below this a difference of a few says nothing
SMALL = 100
# R2 operations (developers.cloudflare.com/r2/pricing): these are class B, the deletes and aborts cost nothing, the rest is A
CLASS_B = {"HeadBucket", "HeadObject", "GetObject", "UsageSummary", "GetBucketEncryption", "GetBucketLocation", "GetBucketCors", "GetBucketLifecycleConfiguration"}
FREE = {"DeleteObject", "DeleteObjects", "DeleteBucket", "AbortMultipartUpload"}

ROWS = [
    ("requests", "Worker requests"),
    ("d1_read", "D1 rows read"),
    ("d1_written", "D1 rows written"),
    ("r2_a", "R2 class A operations"),
    ("r2_b", "R2 class B operations"),
    ("do_requests", "Durable Object requests"),
    ("do_read", "Durable Object rows read"),
    ("do_written", "Durable Object rows written"),
]


def toml(pattern):
    m = re.search(pattern, (WORKER / "wrangler.toml").read_text(), re.S)
    return m.group(1) if m else None


def bucket_in_analytics():
    """A bucket with a jurisdiction is listed with it in front of its name."""
    name = toml(r'bucket_name = "([^"]+)"')
    where = toml(r'bucket_name = "[^"]+"\s*\njurisdiction = "([^"]+)"')
    return f"{where}_{name}" if where else name


def wrangler(*args):
    return subprocess.run(["npx", "wrangler", *args], cwd=WORKER, capture_output=True, text=True, check=True).stdout


def our_counts(first, last):
    cols = ", ".join(f"COALESCE(SUM({c}), 0) AS {c}" for c, _ in ROWS)
    day = lambda d: (d - dt.date(1970, 1, 1)).days
    sql = f"SELECT {cols} FROM usage_counters WHERE day BETWEEN {day(first)} AND {day(last)}"
    out = wrangler("d1", "execute", toml(r'binding = "DB"\s*\ndatabase_name = "([^"]+)"'), "--remote", "--json", "--command", sql)
    return json.loads(out[out.index("["):])[0]["results"][0]


def token():
    if os.environ.get("CLOUDFLARE_API_TOKEN"):
        return os.environ["CLOUDFLARE_API_TOKEN"]
    out = wrangler("auth", "token", "--json")
    return json.loads(out[out.index("{"):])["token"]


def ask(tok, account, dataset, filters, fields):
    """One dataset per query: a name Cloudflare has changed costs one line of the table, not all of it."""
    where = ", ".join(f"{k}: {json.dumps(v)}" for k, v in filters.items())
    query = f"query {{ viewer {{ accounts(filter: {{accountTag: {json.dumps(account)}}}) {{ {dataset}(limit: 10000, filter: {{{where}}}) {{ {fields} }} }} }} }}"
    req = urllib.request.Request(API, json.dumps({"query": query}).encode(), {"Authorization": "Bearer " + tok, "Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        body = json.load(r)
    if body.get("errors"):
        raise RuntimeError(body["errors"][0].get("message", "refused"))
    return body["data"]["viewer"]["accounts"][0][dataset]


def cloudflare_counts(first, last):
    account = os.environ.get("CLOUDFLARE_ACCOUNT_ID")
    if not account:
        sys.exit("set CLOUDFLARE_ACCOUNT_ID (npx wrangler whoami shows it)")
    tok = token()
    script = toml(r'^name = "([^"]+)"') or "foxsync"
    databases = re.findall(r'database_id = "([^"]+)"', (WORKER / "wrangler.toml").read_text())
    bucket = bucket_in_analytics()
    days = {"date_geq": str(first), "date_leq": str(last)}
    times = {"datetime_geq": f"{first}T00:00:00Z", "datetime_leq": f"{last}T23:59:59Z"}
    out, errors, extra = {}, {}, {}

    def part(keys, fn):
        try:
            out.update(fn())
        except Exception as e:  # noqa: BLE001 - shown in the table, never the token
            for k in keys:
                errors[k] = str(e)[:120]

    def workers():
        rows = ask(tok, account, "workersInvocationsAdaptive", {**times, "scriptName": script}, "sum { requests } quantiles { cpuTimeP50 }")
        if rows:
            extra["cpu_ms_p50"] = rows[0]["quantiles"]["cpuTimeP50"] / 1000
        return {"requests": sum(r["sum"]["requests"] for r in rows)}

    def d1():
        rows = ask(tok, account, "d1AnalyticsAdaptiveGroups", {**days, "databaseId_in": databases}, "sum { rowsRead rowsWritten }")
        return {"d1_read": sum(r["sum"]["rowsRead"] for r in rows), "d1_written": sum(r["sum"]["rowsWritten"] for r in rows)}

    def r2():
        rows = ask(tok, account, "r2OperationsAdaptiveGroups", {**times, "bucketName": bucket}, "dimensions { actionType } sum { requests }")
        return r2_classes({r["dimensions"]["actionType"]: r["sum"]["requests"] for r in rows})

    def objects():
        rows = ask(tok, account, "durableObjectsInvocationsAdaptiveGroups", {**days, "scriptName": script}, "sum { requests }")
        return {"do_requests": sum(r["sum"]["requests"] for r in rows)}

    def object_rows():
        rows = ask(tok, account, "durableObjectsPeriodicGroups", days, "sum { rowsRead rowsWritten }")
        return {"do_read": sum(r["sum"]["rowsRead"] for r in rows), "do_written": sum(r["sum"]["rowsWritten"] for r in rows)}

    part(["requests"], workers)
    part(["d1_read", "d1_written"], d1)
    part(["r2_a", "r2_b"], r2)
    part(["do_requests"], objects)
    part(["do_read", "do_written"], object_rows)
    return out, errors, extra


def r2_classes(by_action):
    return {
        "r2_a": sum(n for a, n in by_action.items() if a not in CLASS_B and a not in FREE),
        "r2_b": sum(n for a, n in by_action.items() if a in CLASS_B),
    }


def compare(ours, theirs, errors):
    lines, off = [f"{'':30}{'counted':>14}{'Cloudflare':>14}{'difference':>12}"], []
    for key, name in ROWS:
        a = ours.get(key, 0)
        if key not in theirs:
            lines.append(f"{name:30}{a:>14}{'-':>14}  not compared: {errors.get(key, 'no figure')}")
            continue
        b = theirs[key]
        diff = 0 if a == b else (a - b) / b if b else float("inf")
        verdict = ""
        if abs(diff) > TOLERANCE:
            if max(a, b) < SMALL:
                verdict = "  too few to judge"
            else:
                verdict = "  OFF"
                off.append(name)
        lines.append(f"{name:30}{a:>14}{b:>14}{diff:>+12.0%}{verdict}")
    return lines, off


def self_test():
    ours = {"requests": 1000, "d1_read": 5000, "d1_written": 300, "r2_a": 3, "r2_b": 900}
    theirs = {"requests": 1050, "d1_read": 9000, "d1_written": 300, "r2_a": 5, "r2_b": 900}
    lines, off = compare(ours, theirs, {"do_requests": "made up"})
    assert off == ["D1 rows read"], off
    assert any("too few" in x and "class A" in x for x in lines), lines
    assert any("made up" in x for x in lines), lines
    assert r2_classes({"PutObject": 2, "ListObjects": 1, "GetObject": 4, "HeadObject": 1, "DeleteObject": 9}) == {"r2_a": 3, "r2_b": 5}
    assert toml(r'binding = "DB"\s*\ndatabase_name = "([^"]+)"') and bucket_in_analytics() == "eu_foxsync-blobs"
    print("self-test passed")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--days", type=int, default=7)
    ap.add_argument("--to", type=dt.date.fromisoformat, help="last day compared (default: yesterday, UTC)")
    ap.add_argument("--self-test", action="store_true")
    args = ap.parse_args()
    if args.self_test:
        return self_test()
    last = args.to or dt.datetime.now(dt.timezone.utc).date() - dt.timedelta(days=1)
    first = last - dt.timedelta(days=args.days - 1)
    theirs, errors, extra = cloudflare_counts(first, last)
    lines, off = compare(our_counts(first, last), theirs, errors)
    print(f"{first} to {last} (UTC)\n")
    print("\n".join(lines))
    if "cpu_ms_p50" in extra:
        print(f"\nCPU time of a request, median: {extra['cpu_ms_p50']:.1f} ms. Type it under Admin, Costs, Prices and assumptions if it differs.")
    print("\nOff by more than 10 %: " + (", ".join(off) if off else "nothing"))
    print("Too low: instances that stopped before writing, or work outside this Worker. Too high: something counted twice.")
    return 1 if off else 0


if __name__ == "__main__":
    sys.exit(main())
