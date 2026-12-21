"""Exercise the release runner without invoking Docker or a remote service."""

import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest import mock

if __package__:
    from . import run, test_compare
else:
    import run
    import test_compare


BASE = "ghcr.io/anaregdesign/searchlight@sha256:" + "a"*64
CANDIDATE = "localhost:5000/searchlight:local-v2"
ARGS = ["--baseline", BASE, "--candidate", CANDIDATE, "--documents", "32",
        "--samples", "1", "--modes", "direct", "--scenarios", "transit"]


class RunnerTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.output = Path(temp.name).resolve() / "new run"
        self.args = [*ARGS, "--output", str(self.output)]
        stack = contextlib.ExitStack()
        self.addCleanup(stack.close)
        self.shell = stack.enter_context(mock.patch.object(run.subprocess, "run", side_effect=self.fixture))
        stack.enter_context(contextlib.redirect_stdout(io.StringIO()))

    def fixture(self, cmd, *, cwd, env, check):
        self.assertTrue(check)
        self.assertEqual(cwd, run.ROOT)
        self.assertEqual(cmd, ["scripts/check-hitch.sh", "direct", "--benchmark"])
        self.assertEqual(env["SEARCHLIGHT_BENCH_DOCUMENTS"], "32")
        self.assertEqual(env["SEARCHLIGHT_BENCH_SAMPLES"], "1")
        self.assertEqual(env["SEARCHLIGHT_BENCH_SCENARIO"], "transit")
        path = Path(env["SEARCHLIGHT_BENCH_OUTPUT"])
        self.assertTrue(path.is_absolute())
        self.assertFalse(path.exists())
        test_compare.fixture(path, env["SEARCHLIGHT_BENCH_PROJECTION"] == "true")
        file = path / "environment.json"
        data = run.read_json(file)
        image = env["SEARCHLIGHT_TEST_IMAGE"]
        data.update(image_reference=image, image_id="sha256:" + ("a" if image == BASE else "b")*64)
        file.write_text(json.dumps(data))

    def test_defaults(self):
        plan = run.make_plan(BASE, CANDIDATE)
        self.assertEqual((plan["rounds"], plan["samples"], plan["documents"]), (1, 40, 512))
        self.assertTrue(plan["baseline_projection"] and plan["candidate_projection"])
        self.assertEqual([(p["mode"], p["scenario"]) for p in plan["pairs"]],
                         [(mode, scenario) for mode in ("direct", "gateway")
                          for scenario in ("transit", "catalog", "manuals", "support")])

    def test_reversed_rounds_and_offline_replay(self):
        with mock.patch.dict(os.environ, SEARCHLIGHT_TEST_SUBNET="inherited-subnet", PRIVATE="do-not-log"):
            run.main([*self.args, "--rounds", "2", "--baseline-projection", "false"])
        envs = [call.kwargs["env"] for call in self.shell.call_args_list]
        self.assertEqual([e["SEARCHLIGHT_TEST_IMAGE"] for e in envs], [BASE, CANDIDATE, CANDIDATE, BASE])
        self.assertTrue(all(e["SEARCHLIGHT_TEST_SUBNET"] == "inherited-subnet" for e in envs))
        summary = self.output / "summary.md"
        expected = summary.read_text()
        summary.unlink()
        for pair in run.load_plan(self.output)["pairs"]:
            self.assertIn(pair["comparison"], expected)
            report = self.output / pair["comparison"]
            self.assertIn("30 → 20 RPCs", report.read_text())
            report.unlink()
        self.shell.reset_mock()
        run.main(["--report", str(self.output)])
        self.shell.assert_not_called()
        self.assertEqual(expected, summary.read_text())
        for file in self.output.rglob("*"):
            if file.is_file():
                self.assertIn(file.suffix, (".json", ".md"))
                self.assertNotIn("do-not-log", file.read_text())
        self.assertEqual(len(list(self.output.rglob("comparison.md"))), 2)

    def test_gateway_and_selected_scenarios(self):
        observed = []
        def fixture(cmd, *, env, **kwargs):
            side = Path(env["SEARCHLIGHT_BENCH_OUTPUT"])
            scenario = env["SEARCHLIGHT_BENCH_SCENARIO"]
            observed.append((cmd[1], scenario, env["SEARCHLIGHT_BENCH_PROJECTION"]))
            side.mkdir()
            image = env["SEARCHLIGHT_TEST_IMAGE"]
            meta = dict(mode=cmd[1], image_reference=image, image_id="sha256:" + "a"*64)
            data = dict(scenario=scenario, samples=40, documents=512, projection=side.name == "baseline",
                        workload_version=1, schema_version=1)
            (side / "environment.json").write_text(json.dumps(meta))
            (side / "workload.json").write_text(json.dumps(data))
        self.shell.side_effect = fixture
        with mock.patch.object(run.compare, "compare", return_value="paired"):
            run.main(["--baseline", BASE, "--candidate", CANDIDATE, "--output", str(self.output),
                      "--modes", "gateway", "--scenarios", "support", "catalog", "manuals",
                      "--candidate-projection", "false"])
        self.assertEqual(observed, [("gateway", scenario, projection)
                                    for scenario in ("support", "catalog", "manuals")
                                    for projection in ("true", "false")])

    def test_preserves_partial_results_on_error(self):
        def fail_second(*args, **kwargs):
            if self.shell.call_count == 2:
                raise subprocess.CalledProcessError(2, args[0])
            self.fixture(*args, **kwargs)
        self.shell.side_effect = fail_second
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            run.main([*self.args, "--rounds", "2"])
        self.assertEqual(self.shell.call_count, 2)
        plan = run.load_plan(self.output)
        self.assertTrue((self.output / plan["pairs"][0]["baseline"] / "metrics.json").is_file())
        self.assertFalse((self.output / "summary.md").exists())
        with self.assertRaises(FileExistsError):
            run.execute(self.output, plan)

    def test_rejects_drift_and_unsafe_plan(self):
        run.main([*self.args, "--rounds", "2"])
        pair = run.load_plan(self.output)["pairs"][1]
        self.shell.reset_mock()
        side = self.output / pair["candidate"]
        for file, changes in (
            (side / "environment.json", {"image_reference": BASE, "image_id": "sha256:"+"c"*64,
                                         "mode": "gateway"}),
            (side / "workload.json", {"projection": False, "scenario": "support", "documents": 33,
                                      "samples": 2, "workload_version": 2}),
            (self.output / "plan.json", {"pairs": [{"comparison": "../other.md"}]}),
        ):
            original = file.read_text()
            for key, value in changes.items():
                with self.subTest(key=key), self.assertRaises(ValueError):
                    file.write_text(json.dumps(dict(json.loads(original), **{key: value})))
                    run.execute(self.output)
                file.write_text(original)
        self.shell.assert_not_called()

    def test_rejects_invalid_inputs_before_execution(self):
        for bad in (dict(rounds=0), dict(rounds=101), dict(samples=0), dict(samples=10001),
                    dict(documents=31), dict(documents=8193), dict(scenarios=["invalid"]),
                    dict(modes=["direct", "direct"]), dict(modes=[]), dict(baseline_projection=1)):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                run.make_plan(BASE, CANDIDATE, **bad)
        for image in ("", "-option", "user:pass@registry/app", "name@sha256:123", "tag/$VAR", "../name"):
            with self.subTest(image=image), self.assertRaises(ValueError):
                run.make_plan(image, CANDIDATE)
        plan = run.make_plan(BASE, CANDIDATE, scenarios=["support"], documents=100000)
        with self.assertRaises(ValueError):
            run.execute(run.ROOT / "ignored", plan)
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            run.main([*self.args, "--report", str(self.output)])
        self.shell.assert_not_called()


if __name__ == "__main__":
    unittest.main()
