"""Small standalone fixtures with a partial page and a partial query cycle."""

import json
import tempfile
import unittest
from pathlib import Path

if __package__:
    from . import compare
else:
    import compare


def fixture(folder, projection):
    folder.mkdir()
    env = dict(mode="direct", go="go version go1.26.11", fixture_sha256="f"*64,
               runner_sha256="b"*64, docker=dict(cpus=4, memory=2**32, arch="arm64", version="29"))
    run = dict(schema_version=1, workload_version=1, scenario="transit", documents=32, samples=1, projection=projection, errors=0, corpus_sha256="a"*64,
               results_sha256="", stages=[], rpcs=20 if projection else 30)
    pages = dict(rare=1, common=10, all=8, any=10, phrase_cjk=4, render_titles=10,
                 page_two=10, concurrent=29)
    for i, name in enumerate(compare.expectations("transit", 32, 1, projection)[0]):
        n = 4 if name == "concurrent" else 1
        wait = 1250 if name in compare.WRITES else 0
        stage = dict(name=name, operations=n, workers=n, rpcs=11 if not projection and name == "render_titles" else n,
                     errors=0, rpc_errors=0, sha256=f"{i:064x}", elapsed_ms=1000+wait, pacing_ms=wait,
                     p50_ms=3, p95_ms=4, p99_ms=5, ops_per_second=n, wall_ops_per_second=1000*n/(1000+wait))
        if wait:
            stage["documents"] = stage["documents_per_second"] = 32 if name == "ingest" else 1
        if name in pages:
            stage["hits"] = pages[name]
            if name != "page_two":
                stage.update(judged_queries=n, mean_ndcg_at_10=1, precision_at_10=pages[name]/(10*n))
        run["results_sha256"] = compare.chain(run["results_sha256"], stage)
        run["stages"].append(stage)
    metrics = []

    def add(name, value, **labels):
        metric = dict(__name__="searchlight_"+name, instance="server:8080", job="searchlight",
                      component="server", **labels)
        metrics.append(dict(metric=metric, value=value))

    for op, value in dict(describe=1, write=4, search=12, get=3 if projection else 13, analyze=0).items():
        method = "DescribeIndex" if op == "describe" else op.capitalize()
        add("rpc_duration_seconds_count", value, method=method)
        add("rpc_requests_total", value, method=method, code="ok")
        add("http_admitted_requests_total", value, operation=op, outcome="success")
        add("http_admitted_requests_total", 0, operation=op, outcome="error")
        if value:
            add("http_request_duration_seconds_count", value, operation=op, outcome="success")
    for pool in ("search", "write", "other"):
        for reason in ("overloaded", "working_bytes", "draining"):
            add("rpc_admission_rejections_total", 0, pool=pool, reason=reason)
    add("blocks_read_total", 80, index="main.articles")
    for op in ("apply", "batch_get", "batch_get_keys"):
        add("hitch_request_duration_seconds_count", 10, operation=op, outcome="success", index="main.articles")
    add("hitch_request_duration_seconds_count", 2, operation="apply", outcome="conflict", index="main.articles")
    for name, data in (("environment", env), ("workload", run), ("metrics", metrics)):
        (folder / (name + ".json")).write_text(json.dumps(data), encoding="utf-8")


class CompareTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.base = Path(temp.name) / "base"
        self.candidate = Path(temp.name) / "candidate"
        fixture(self.base, False)
        fixture(self.candidate, True)

    def test_valid_pair(self):
        output = compare.compare(self.base, self.candidate)
        self.assertIn("30 → 20 RPCs", output)
        self.assertIn("| render_titles | 1 | 11 → 1 |", output)
        self.assertIn("| apply | 12 | 12 |", output)
        self.assertIn("32.0 / 14.2", output)

    def test_same_interface_across_future_releases(self):
        for path in (self.base, self.candidate):
            compare.compare(path, path)

    def test_scenario_counts(self):
        for scenario, projected, expected in (("manuals", True, 1+16+1024+80),
                                               ("catalog", True, 1+16+160),
                                               ("catalog", False, 1+16+960),
                                               ("support", True, 1+16+360)):
            stages, calls = compare.expectations(scenario, 512, 40, projected)
            self.assertEqual(expected, sum(calls.values()))
            self.assertEqual(expected, 1+sum(s.rpcs for s in stages.values()))

    def test_refuses_mismatched_pairs(self):
        for name, edit in (
            ("environment", lambda e: e.update(mode="gateway")),
            ("environment", lambda e: e.update(runner_sha256="0"*64)),
            ("environment", lambda e: e.update(fixture_sha256="0"*64)),
            ("environment", lambda e: e["docker"].update(memory=1)),
            ("environment", lambda e: e.update(go="go1.25")),
            ("workload", lambda r: r.update(projection=False)),
            ("workload", lambda r: r.update(schema_version=2)),
            ("workload", lambda r: r.update(workload_version=0)),
            ("workload", lambda r: r.update(scenario="support")),
            ("workload", lambda r: r.update(errors=1)),
            ("workload", lambda r: r.update(rpcs=31)),
            ("workload", lambda r: r.update(documents=35)),
            ("workload", lambda r: r.update(corpus_sha256="0"*64)),
            ("workload", lambda r: r.update(results_sha256="0"*64)),
            ("workload", lambda r: r["stages"].reverse()),
            ("workload", lambda r: r["stages"][-1].update(hits=0)),
            ("workload", lambda r: r["stages"][-1].update(mean_ndcg_at_10=.5)),
            ("workload", lambda r: r["stages"][-1].update(sha256="0"*64)),
            ("workload", lambda r: r["stages"][-1].update(workers=1)),
            ("workload", lambda r: r["stages"][-2].update(rpcs=11)),
            ("workload", lambda r: r["stages"][0].update(p95_ms=float("nan"))),
            ("metrics", lambda rows: rows[0].update(value=0)),
            # Preserve the total while moving a sample from write to describe.
            ("metrics", lambda rows: (rows[0].update(value=2), rows[5].update(value=3))),
            ("metrics", lambda rows: rows[1]["metric"].update(code="internal")),
            ("metrics", lambda rows: rows[1]["metric"].update(method="describe")),
            ("metrics", lambda rows: rows[0]["metric"].update(outcome="success")),
            ("metrics", lambda rows: rows[0]["metric"].pop("method")),
            ("metrics", lambda rows: rows[3].update(value=1)),
            ("metrics", lambda rows: rows[4]["metric"].update(outcome="rejected")),
            ("metrics", lambda rows: next(r for r in rows if "reason" in r["metric"]).update(value=1)),
            ("metrics", lambda rows: rows.append(rows[0])),
        ):
            with self.subTest(file=name, line=edit.__code__.co_firstlineno):
                path = self.candidate / (name+".json")
                original = path.read_text()
                data = json.loads(original)
                edit(data)
                path.write_text(json.dumps(data))
                with self.assertRaises(ValueError):
                    compare.compare(self.base, self.candidate)
                path.write_text(original)


if __name__ == "__main__":
    unittest.main()
