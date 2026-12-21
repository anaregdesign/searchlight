"""Validate two fresh Searchlight benchmark runs before rendering Markdown."""

import argparse
import hashlib
import json
import math
import re
from collections import Counter
from dataclasses import dataclass
from pathlib import Path

QUERIES = ("rare", "common", "all", "any", "phrase_cjk", "miss")
WRITES = ("ingest", "write", "replace", "delete")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def count(value, name):
    require(type(value) is int and value >= 0, f"invalid count for {name}")
    return value


def number(value):
    require(type(value) in (int, float) and math.isfinite(value), "expected finite number")
    return value


def sha(value):
    require(re.fullmatch("[a-f0-9]{64}", value), "invalid SHA-256")
    return value


def chain(previous, stage):
    # Match the Go runner's hash of the compact JSON array in measurement order.
    data = json.dumps([previous, stage["name"], sha(stage["sha256"])], separators=(",", ":"))
    return hashlib.sha256(data.encode()).hexdigest()


@dataclass
class Stage:
    operations: int
    rpcs: int
    hits: int = 0
    judged: int = 0
    workers: int = 1
    documents: int = 0
    pauses: int = 0


def expectations(scenario, n, k, projection):
    """Derive counts from scenario definitions independently of the Go runner."""
    batches = (n + 31) // 32
    stages = {"ingest": Stage(batches, batches, documents=n, pauses=(batches+15)//16)}
    calls = dict(describe=1, write=batches, get=0, search=0)
    if scenario == "transit":
        calls.update(write=batches + 3*k, get=(3 if projection else 13)*k, search=12*k)
        for name in WRITES[1:]:
            stages[name] = Stage(k, k, documents=k, pauses=(k+7)//8)
            stages["verify_" + name] = Stage(k, k)
        rail = (n + 7)//8 + (n + 2)//8
        widths = (1, 10, min(10, rail), 10, min(10, (n+7)//8), 0)
        for name, width in zip(QUERIES, widths):
            stages[name] = Stage(k, k, width*k, k if width else 0)
        stages["page_two"] = Stage(k, k, 10*k)
        stages["render_titles"] = Stage(k, k if projection else 11*k, 10*k, k)
        hits = sum(widths[i % len(widths)] for i in range(4*k))
        stages["concurrent"] = Stage(4*k, 4*k, hits, 4*k - 4*k//len(widths), workers=4)
    elif scenario == "catalog":
        calls.update(get=0 if projection else 20*k, search=4*k)
        groups = (0, 0, 0, 0, 1, 1, 2, 3)
        sizes = Counter(groups[i % 8] for i in range(n))
        stages["sku"] = Stage(k, k, k, k)
        stages["category"] = Stage(k, k, sum(min(10, sizes[groups[i % 8]]) for i in range(k)), k)
        stages["attributes"] = Stage(k, k, 10*k, k)
        stages["catalog_titles"] = Stage(k, k if projection else 21*k, 20*k, k)
    elif scenario == "manuals":
        require(n <= 8192, "manual collection too large")
        calls.update(get=2*n, search=2*k)
        for name in ("manual_first", "manual_reverse"):
            stages[name] = Stage(n, n)
        stages["manual_rare"] = Stage(k, k, k, k)
        stages["manual_phrase"] = Stage(k, k, sum((1, 3, 7, 10)[i % 4] for i in range(k)), k)
    elif scenario == "support":
        calls.update(write=batches+k, get=2*k, search=6*k)
        stages["live_updates"] = Stage(4*k, 4*k, 3*k, 3*k, workers=4, documents=3*k, pauses=(k+7)//8)
        stages["verify_updates"] = Stage(k, 5*k, k, k)
    else:
        raise ValueError("unknown scenario")
    return stages, {op: total for op, total in calls.items() if total}


def check_workload(run, projection):
    require(run["schema_version"] == run["workload_version"] == 1, "unsupported benchmark version")
    n, k = count(run["documents"], "documents"), count(run["samples"], "samples")
    require(32 <= n <= 100000 and 1 <= k <= 10000, "unsupported workload size")
    require(type(projection) is bool and run["projection"] is projection, "wrong projection")
    require(count(run["errors"], "errors") == 0 and not run.get("error"), "runner reported errors")
    sha(run["corpus_sha256"])
    expected, calls = expectations(run["scenario"], n, k, projection)
    require(tuple(s["name"] for s in run["stages"]) == tuple(expected), "unexpected stages or stage order")
    result, total = "", 1  # DescribeIndex is outside the timed stages.
    for s in run["stages"]:
        name = s["name"]
        shape = expected[name]
        ops, docs, judged = shape.operations, shape.documents, shape.judged
        for key, amount in (("workers", shape.workers), ("operations", ops), ("rpcs", shape.rpcs),
                            ("errors", 0), ("rpc_errors", 0), ("documents", docs),
                            ("hits", shape.hits), ("judged_queries", judged)):
            default = 0 if key in ("documents", "hits", "judged_queries") else None
            require(count(s.get(key, default), key) == amount, f"{name} wrong {key}")
        require(not s.get("first_error"), f"{name} reported errors")
        precision = min(1, shape.hits/(10*judged)) if judged else 0
        require(number(s.get("precision_at_10", 0)) == precision, f"{name} wrong precision")
        ndcg = number(s.get("mean_ndcg_at_10", 0))
        require((0 < ndcg <= 1) if judged else ndcg == 0, f"{name} invalid nDCG")
        if judged and name not in ("any", "concurrent", "attributes", "catalog_titles"):
            require(ndcg == 1, f"{name} invalid binary relevance")
        wall, pause = number(s["elapsed_ms"]), number(s["pacing_ms"])
        active = wall - pause
        require(pause >= 1250*shape.pauses if shape.pauses else pause == 0, f"{name} wrong pacing")
        require(0 < number(s["p50_ms"]) <= number(s["p95_ms"]) <= number(s["p99_ms"]) <= active,
                f"{name} invalid percentiles")
        for key, target in (("ops_per_second", 1000*ops/active),
                            ("wall_ops_per_second", 1000*ops/wall),
                            ("documents_per_second", 1000*docs/active)):
            require(math.isclose(number(s.get(key, 0)), target), f"{name} wrong {key}")
        total += shape.rpcs
        result = chain(result, s)
    require(count(run["rpcs"], "rpcs") == total == sum(calls.values()), "incorrect RPC total")
    require(sha(run["results_sha256"]) == result, "stage digest chain mismatch")
    return calls


def check_metrics(rows, calls):
    seen = set()
    handlers, durations, transport, admitted, rejected = {}, {}, {}, {}, {}
    labels_by_metric = {
        "searchlight_rpc_requests_total": {"method", "code"},
        "searchlight_rpc_duration_seconds_count": {"method"},
        "searchlight_http_request_duration_seconds_count": {"operation", "outcome"},
        "searchlight_http_admitted_requests_total": {"operation", "outcome"},
        "searchlight_rpc_admission_rejections_total": {"pool", "reason"},
    }
    hitch = Counter()
    for row in rows:
        labels, value = row["metric"], number(row["value"])
        require((labels["instance"], labels["job"], labels["component"]) ==
                ("server:8080", "searchlight", "server"), "wrong Prometheus target")
        key = tuple(sorted(labels.items()))
        require(key not in seen, "duplicate Prometheus series")
        seen.add(key)
        metric = labels["__name__"]
        if metric in labels_by_metric:
            require(set(labels) - {"__name__", "instance", "job", "component"} == labels_by_metric[metric],
                    f"unexpected labels for {metric}")
        if metric == "searchlight_rpc_requests_total":
            require(labels["code"] == "ok", "failed handler")
            handlers[labels["method"]] = count(value, metric)
        elif metric == "searchlight_rpc_duration_seconds_count":
            durations[labels["method"]] = count(value, metric)
        elif metric == "searchlight_http_request_duration_seconds_count":
            require(labels["outcome"] == "success", "failed HTTP request")
            transport[labels["operation"]] = count(value, metric)
        elif metric == "searchlight_http_admitted_requests_total":
            admitted[labels["operation"], labels["outcome"]] = count(value, metric)
        elif metric == "searchlight_rpc_admission_rejections_total":
            rejected[labels["pool"], labels["reason"]] = count(value, metric)
        elif labels.get("index") == "main.articles":
            if metric == "searchlight_blocks_read_total":
                hitch["blocks read"] = count(value, metric)
            elif metric == "searchlight_hitch_request_duration_seconds_count":
                # Racing with background merges can produce internal conflicts.
                # Count every attempt, including those retried by the Server.
                op = labels["operation"]
                require(op in ("batch_get", "batch_get_keys", "apply", "scan"), "unknown Hitch operation")
                require(labels["outcome"] in ("success", "conflict"), "failed Hitch request")
                hitch[op] += count(value, metric)
    methods = {"describe": "DescribeIndex", "write": "Write", "search": "Search",
               "get": "Get", "analyze": "Analyze"}
    expected = {method: calls.get(op, 0) for op, method in methods.items()}
    require(handlers == durations == expected, "handler counts or durations mismatch")
    require(transport == calls, "HTTP histogram mismatch")
    require(admitted == {(op, result): calls.get(op, 0) if result == "success" else 0
                         for op in methods for result in ("success", "error")},
            "admitted HTTP counter mismatch")
    require(rejected == {(pool, reason): 0 for pool in ("search", "write", "other")
                         for reason in ("overloaded", "working_bytes", "draining")},
            "admission rejection counter mismatch")
    require(all(hitch[k] > 0 for k in ("apply", "batch_get", "batch_get_keys", "blocks read")),
            "missing article storage measurements")
    return hitch


def load(path, projection=None):
    def read(name):
        return json.loads((path / f"{name}.json").read_text(encoding="utf-8"))

    env, run = read("environment"), read("workload")
    require(env["mode"] in ("direct", "gateway") and env["go"], "invalid runtime")
    sha(env["runner_sha256"])
    sha(env["fixture_sha256"])
    docker = env["docker"]
    require(docker["arch"] and docker["version"] and count(docker["cpus"], "cpus")
            and count(docker["memory"], "memory"), "invalid Docker environment")
    calls = check_workload(run, run["projection"] if projection is None else projection)
    return env, run, check_metrics(read("metrics"), calls)


def compare(base, candidate):
    env, before, a = load(base)
    other, after, b = load(candidate)
    for key in ("mode", "runner_sha256", "fixture_sha256", "go", "docker"):
        require(env[key] == other[key], f"different {key}")
    for key in ("scenario", "documents", "samples", "corpus_sha256", "results_sha256"):
        require(before[key] == after[key], f"different {key}")
    lines = [
        f"### {env['mode'].title()} · {before['scenario']} · {before['documents']} documents · {before['samples']} samples",
        "",
        f"Title projection {before['projection']} → {after['projection']}, {before['rpcs']} → {after['rpcs']} RPCs including DescribeIndex. "
        "Throughput shows active / wall operations per second. Ingest uses documents per second.",
        "",
        "| Stage | Ops | RPCs | p50 ms | p95 ms | Throughput | nDCG@10 |",
        "|---|---:|---:|---:|---:|---:|---:|",
    ]

    def throughput(stage):
        units = stage["documents"] if stage["name"] == "ingest" else stage["operations"]
        return f"{1000*units/(stage['elapsed_ms']-stage['pacing_ms']):.1f} / {1000*units/stage['elapsed_ms']:.1f}"

    for x, y in zip(before["stages"], after["stages"]):
        for key in ("sha256", "hits", "judged_queries", "precision_at_10", "mean_ndcg_at_10"):
            require(x.get(key) == y.get(key), f"{x['name']} different {key}")
        ndcg = f"{x['mean_ndcg_at_10']:.3f}" if x.get("judged_queries") else "—"
        lines.append(f"| {x['name']} | {x['operations']} | {x['rpcs']} → {y['rpcs']} | "
                     f"{x['p50_ms']:.2f} → {y['p50_ms']:.2f} | {x['p95_ms']:.2f} → {y['p95_ms']:.2f} | "
                     f"{throughput(x)} → {throughput(y)} | {ndcg} |")
    lines.extend(("", "Prometheus totals for `main.articles` on the Server include retried Hitch calls.",
                  "", "| Measurement | Baseline | Candidate |", "|---|---:|---:|"))
    for key in sorted(set(a) | set(b)):
        lines.append(f"| {key} | {a[key]} | {b[key]} |")
    return "\n".join(lines)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    args = parser.parse_args()
    try:
        print(compare(args.baseline, args.candidate))
    except (OSError, ValueError, KeyError, TypeError, OverflowError) as error:
        parser.error(str(error))
