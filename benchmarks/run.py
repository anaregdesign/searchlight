"""Run paired Searchlight benchmarks or rebuild their Markdown reports offline."""

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys

# The fixture records checkout cleanliness. Running this CLI must not add a
# __pycache__ directory beside the comparator in an otherwise clean checkout.
if __name__ == "__main__":
    sys.dont_write_bytecode = True
if __package__:
    from . import compare
else:
    import compare


ROOT = Path(__file__).resolve().parents[1]
MODES = ("direct", "gateway")
SCENARIOS = ("transit", "catalog", "manuals", "support")
SIDES = ("baseline", "candidate")
# Support repository names, registry ports, local tags and pinned SHA-256 refs.
# Exclude URLs, embedded credentials and shell/Compose interpolation.
IMAGE = re.compile(
    r"(?:[a-z0-9][a-z0-9.-]*:[0-9]+/)?"
    r"[a-z0-9]+(?:(?:[./]|_{1,2}|-+)[a-z0-9]+)*"
    r"(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[0-9a-f]{64})?"
)


def make_plan(baseline, candidate, *, baseline_projection=True, candidate_projection=True,
              scenarios=SCENARIOS, modes=MODES, rounds=1, documents=512, samples=40):
    for side, image, projection in (("baseline", baseline, baseline_projection),
                                    ("candidate", candidate, candidate_projection)):
        if not isinstance(image, str) or not IMAGE.fullmatch(image):
            raise ValueError(f"invalid {side} image reference")
        if type(projection) is not bool:
            raise ValueError(f"invalid {side} projection")
    for name, items, choices in (("modes", modes, MODES), ("scenarios", scenarios, SCENARIOS)):
        if (not isinstance(items, (list, tuple)) or not items or len(items) > len(choices)
                or any(item not in choices for item in items) or len(set(items)) != len(items)):
            raise ValueError(f"invalid or duplicate {name}")
    limit = 8192 if "manuals" in scenarios else 100000
    for name, value, low, high in (("documents", documents, 32, limit),
                                   ("samples", samples, 1, 10000), ("rounds", rounds, 1, 100)):
        if type(value) is not int or not low <= value <= high:
            raise ValueError(f"{name} must be in {low}..{high}")
    pairs = []
    for n in range(1, rounds + 1):
        order = SIDES if n % 2 else SIDES[::-1]
        for mode in modes:
            for scenario in scenarios:
                folder = f"round-{n:02d}/{mode}/{scenario}"
                pairs.append(dict(round=n, mode=mode, scenario=scenario, order=list(order),
                                  baseline=f"{folder}/baseline", candidate=f"{folder}/candidate",
                                  comparison=f"{folder}/comparison.md"))
    return dict(format=1, schema_version=1, workload_version=1, baseline=baseline, candidate=candidate,
                baseline_projection=baseline_projection, candidate_projection=candidate_projection,
                scenarios=list(scenarios), modes=list(modes), rounds=rounds,
                documents=documents, samples=samples, pairs=pairs)


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


def load_plan(folder):
    saved = read_json(folder / "plan.json")
    # Derive run directories and ordering again from validated options. Never
    # treat paths supplied by a downloaded report as output instructions.
    if type(saved) is not dict or saved.get("format") != 1:
        raise ValueError("unsupported benchmark plan")
    fixed = ("format", "schema_version", "workload_version", "pairs")
    plan = make_plan(**{k: v for k, v in saved.items() if k not in fixed})
    if plan != saved:
        raise ValueError("inconsistent benchmark plan")
    return plan


def check_run(path, plan, pair, side, images):
    env = read_json(path / "environment.json")
    data = read_json(path / "workload.json")
    expected = dict(schema_version=plan["schema_version"], workload_version=plan["workload_version"],
                    scenario=pair["scenario"], documents=plan["documents"], samples=plan["samples"],
                    projection=plan[side + "_projection"])
    if env["mode"] != pair["mode"] or env["image_reference"] != plan[side]:
        raise ValueError(f"{path}: mode or image reference differs from plan")
    for key, value in expected.items():
        if type(data[key]) is not type(value) or data[key] != value:
            raise ValueError(f"{path}: {key} differs from plan")
    image = env["image_id"]
    if not isinstance(image, str) or not re.fullmatch(r"sha256:[0-9a-f]{64}", image):
        raise ValueError(f"{path}: invalid image ID")
    if images.setdefault(side, image) != image:
        raise ValueError(f"{path}: {side} image ID changed during the comparison")


def measure(path, plan, pair, side):
    # The existing fixture creates the side's own fresh directory. Inherit
    # network settings but record only the explicit plan and fixture results.
    env = dict(os.environ, SEARCHLIGHT_TEST_IMAGE=plan[side],
               SEARCHLIGHT_BENCH_OUTPUT=str(path),
               SEARCHLIGHT_BENCH_DOCUMENTS=str(plan["documents"]),
               SEARCHLIGHT_BENCH_SAMPLES=str(plan["samples"]),
               SEARCHLIGHT_BENCH_SCENARIO=pair["scenario"],
               SEARCHLIGHT_BENCH_PROJECTION=str(plan[side + "_projection"]).lower())
    print(f"Running {path}", flush=True)
    subprocess.run(["scripts/check-hitch.sh", pair["mode"], "--benchmark"],
                   cwd=ROOT, env=env, check=True)


def execute(output, plan=None):
    output = output.expanduser().resolve()
    if output.is_relative_to(ROOT):
        raise ValueError("choose an output directory outside the checkout")
    offline = plan is None
    if offline:
        plan = load_plan(output)
    else:
        output.mkdir(parents=True, exist_ok=False)
        (output / "plan.json").write_text(json.dumps(plan, indent=2) + "\n", encoding="utf-8")

    images = {}
    rows = []
    for pair in plan["pairs"]:
        report = output / pair["comparison"]
        if report.resolve() != report:
            raise ValueError("unexpected symbolic link in report path")
        if not offline:
            report.parent.mkdir(parents=True)
        for side in pair["order"]:
            path = output / pair[side]
            if not offline:
                measure(path, plan, pair, side)
            check_run(path, plan, pair, side, images)
        # Comparison direction is fixed even when the candidate ran first.
        text = compare.compare(output / pair["baseline"], output / pair["candidate"])
        report.write_text(text + "\n", encoding="utf-8")
        rows.append(f"| {pair['round']} | {pair['mode']} | {pair['scenario']} | {pair['order'][0]} | "
                    f"[Comparison]({pair['comparison']}) |")

    lines = ["# Searchlight benchmark", "",
             f"{plan['documents']} documents · {plan['samples']} samples · [Run plan](plan.json)", ""]
    for side in SIDES:
        projection = str(plan[side + "_projection"]).lower()
        lines.append(f"- {side.title()} `{plan[side]}` with projection `{projection}`, image `{images[side]}`")
    lines.extend(("", "| Round | Mode | Scenario | First | Results |", "|---:|---|---|---|---|", *rows))
    summary = output / "summary.md"
    if summary.is_symlink():
        raise ValueError("unexpected symbolic link in summary path")
    summary.write_text("\n".join(lines) + "\n", encoding="utf-8")
    print(summary)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, argument_default=argparse.SUPPRESS)
    parser.add_argument("--report", type=Path, metavar="EXISTING_DIR",
                        help="revalidate the saved plan and regenerate Markdown only")
    parser.add_argument("--output", type=Path, metavar="NEW_DIR", help="new directory outside the checkout")
    for side in SIDES:
        parser.add_argument("--" + side, metavar="IMAGE")
        parser.add_argument("--" + side + "-projection", choices=("true", "false"), help="default true")
    parser.add_argument("--modes", nargs="+", choices=MODES, help="default both")
    parser.add_argument("--scenarios", nargs="+", choices=SCENARIOS, help="default all")
    parser.add_argument("--rounds", type=int, help="1..100, default 1")
    parser.add_argument("--documents", type=int, help="32..100000, at most 8192 for manuals, default 512")
    parser.add_argument("--samples", type=int, help="1..10000, default 40")
    args = vars(parser.parse_args(argv))
    try:
        if "report" in args:
            if len(args) != 1:
                parser.error("--report is a standalone offline operation")
            execute(args["report"])
            return
        if not all(key in args for key in (*SIDES, "output")):
            parser.error("specify --baseline, --candidate and --output, or use --report")
        for side in SIDES:
            key = side + "_projection"
            if key in args:
                args[key] = args[key] == "true"
        output = args.pop("output")
        execute(output, make_plan(**args))
    except (OSError, ValueError, KeyError, TypeError, ArithmeticError, subprocess.CalledProcessError) as err:
        parser.exit(1, f"benchmark stopped: {err}\n")


if __name__ == "__main__":
    main()
