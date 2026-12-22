"""Check every specification section, glossary entry and acceptance row.

reviewed-words.txt records ordinary English and fixed spelling components
approved in review. Use --inventory to inspect source locations before
adding vocabulary. Domain terms belong in the glossary, not the word list.
"""
from collections import Counter
from pathlib import Path
import re
import sys
import unicodedata

ROOT = Path(__file__).resolve().parents[1]
GLOSSARY = "docs/glossary.md"
SCOPE = {"README.md", GLOSSARY, "docs/specification.md", "docs/operations.md",
         "docs/storage.md", "docs/verification.md", "docs/runbook.md",
         "docs/benchmarks.md", "docs/metrics.md", "CHANGELOG.md", "deploy/README.md",
         "docs/maintenance.md", "docs/hosting.md", "docs/authentication.md", "docs/prometheus.md", "docs/environment.md", "docs/configuration.md"}
EXPECTED = [f"SL-{n:02}" for n in range(1, 23)]
WORD = re.compile(r"[^\W\d_]+(?:[-_][\w]+)*", re.UNICODE)


def normalized(text):
    return re.sub(r"[-_\s]+", " ", unicodedata.normalize("NFKC", text).casefold())


def scan(files, inventory=False):
    if set(files) != SCOPE:
        raise ValueError(f"Unclassified or missing document: {set(files) ^ SCOPE}")
    definitions = {}
    names = {}
    for row in files[GLOSSARY].splitlines():
        if not row.startswith("| G"):
            continue
        key, name, meaning, refs = [part.strip() for part in row.strip("|").split("|")]
        if (not re.fullmatch(r"G\d+", key) or not name or not meaning or
            key in definitions or normalized(name) in names or
            any(ref not in EXPECTED for ref in refs.split(", "))):
            raise ValueError(f"Invalid or duplicate glossary row: {row}")
        definitions[key] = name
        names[normalized(name)] = key
    if not names:
        raise ValueError("Missing glossary")
    headings = re.findall(r"^## (SL-\d+) ", "\n".join(files.values()), re.M)
    rows = re.findall(r"^\| (SL-\d+) ", files["docs/verification.md"].split("## Acceptance matrix")[-1], re.M)
    if sorted(headings) != EXPECTED or rows != EXPECTED:
        raise ValueError("Incomplete or duplicate requirements or acceptance matrix")
    hosting = [f"SL-HOST-{n:02}" for n in range(1, 7)]
    for path in ("docs/hosting.md", "docs/verification.md"):
        if re.findall(r"^\| (SL-HOST-\d+) ", files[path], re.M) != hosting:
            raise ValueError(f"Missing, duplicated or reordered hosting claims in {path}")
    events = [f"SL-EVT-{n:02}" for n in range(1, 4)]
    for path in ("docs/maintenance.md", "docs/verification.md"):
        if re.findall(r"^\| (SL-EVT-\d+) ", files[path], re.M) != events:
            raise ValueError(f"Missing, duplicated or reordered maintenance claims in {path}")
    assigned = [f"SL-RECV-{n:02}" for n in range(1, 4)]
    for path in ("docs/maintenance.md", "docs/verification.md"):
        if re.findall(r"^\| (SL-RECV-\d+) ", files[path], re.M) != assigned:
            raise ValueError(f"Missing or duplicated receiver claims in {path}")
    namespaces = [f"SL-NS-{n:02}" for n in range(1, 7)]
    for path, pattern in (("docs/specification.md", r"^### (SL-NS-\d+) "),
                          ("docs/verification.md", r"^\| (SL-NS-\d+) ")):
        if re.findall(pattern, files[path], re.M) != namespaces:
            raise ValueError(f"Missing, duplicated or reordered Namespace claims in {path}")
    words = set((ROOT / "formal/reviewed-words.txt").read_text().split())
    forms = {}
    for name, key in names.items():
        for form in [name, name + "s", name + "es", name[:-1] + "ies" if name.endswith("y") else name]:
            forms[form] = key
    terms = re.compile(r"(?<!\w)(" + "|".join(
        re.escape(t).replace(r"\ ", r"[-_\s]+") for t in sorted(forms, key=len, reverse=True)
    ) + r")(?!\w)", re.I)
    used = Counter()
    errors = []
    for path, content in sorted(files.items()):
        for n, line in enumerate(content.splitlines(), 1):
            # Link destinations are fixed references, not prose.
            text = re.sub(r"\]\([^)]+\)", " ", line)
            if path != GLOSSARY:
                for m in terms.finditer(text):
                    key = forms[normalized(m.group())]
                    used[key] += 1
                    if "-" in m.group() or "_" in m.group() or "  " in m.group():
                        errors.append(f"{path}:{n}: {m.group()} -> {definitions[key]}")
                for old, new in (("key space", "Keyspace"), ("docID", "document ID"),
                                 ("document revision", "version"), ("BM-25", "BM25"),
                                 ("inverted file", "inverted index")):
                    if re.search(r"\b" + re.escape(old) + r"\b", text, re.I):
                        errors.append(f"{path}:{n}: {old} -> {new}")
            for m in WORD.finditer(text):
                word = m.group()
                if inventory:
                    print(f"{path}:{n}:{m.start()+1}\t{word}\t{normalized(word)}")
                elif word.casefold() not in words:
                    errors.append(f"{path}:{n}: unreviewed vocabulary {word!r}")
    if set(used) != set(definitions):
        errors.append(f"Unused glossary entries: {set(definitions) - set(used)}")
    if errors:
        raise ValueError("\n".join(errors))
    return len(names)


def main():
    files = {str(p.relative_to(ROOT)): p.read_text() for p in
             [*ROOT.glob("*.md"), *(ROOT / "docs").rglob("*.md"),
              *(ROOT / "deploy").rglob("*.md")]}
    size = scan(files, "--inventory" in sys.argv)
    if "--test" in sys.argv:
        bad = [
            {"docs/maintenance.md": files["docs/maintenance.md"].replace("| SL-RECV-01 ", "| missing ")},
            {"docs/specification.md": files["docs/specification.md"].replace("### SL-NS-01 ", "### SL-NS-02 ")},
            {"docs/verification.md": files["docs/verification.md"].replace("| SL-NS-05 ", "| missing ")},
            {"docs/future.md": "New scope"},
            {"docs/maintenance.md": files["docs/maintenance.md"].replace("| SL-EVT-01 ", "| SL-EVT-02 ")},
            {"docs/verification.md": files["docs/verification.md"].replace("| SL-EVT-03 ", "| missing ")},
            {"docs/hosting.md": files["docs/hosting.md"].replace("| SL-HOST-01 ", "| SL-HOST-02 ")},
            {"docs/verification.md": files["docs/verification.md"].replace("| SL-HOST-05 ", "| unknown ")},
            {"README.md": files["README.md"] + "\nnewUnreviewedTerm"},
            {"README.md": files["README.md"] + "\nKey space"},
            {"README.md": files["README.md"] + "\nDocument-ID"},
            {GLOSSARY: files[GLOSSARY] + "\n| G999 | INDEX | Duplicate. | SL-01 |"},
            {"docs/storage.md": files["docs/storage.md"].replace("## SL-11", "## SL-10")},
        ]
        for mutation in bad:
            try:
                scan(files | mutation)
            except ValueError:
                continue
            raise ValueError(f"Accepted defective {list(mutation)}")
    print(f"{len(files)} documents, {size} glossary terms, {len(EXPECTED)} requirements", file=sys.stderr)


if __name__ == "__main__":
    main()
