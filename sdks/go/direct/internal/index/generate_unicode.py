"""Rebuild Unicode 17.0.0 tables and conformance vectors for mixed-1.

Run via go generate with Python 3 and curl. Set UCD_DIR to a local copy
of the UCD for offline generation. Neither this script nor the service
uses Python's Unicode tables.
"""
import gzip
import hashlib
import itertools
import json
import os
from pathlib import Path
import subprocess

BASE = "https://www.unicode.org/Public/17.0.0/ucd/"
SHA256 = {
    "auxiliary/GraphemeBreakProperty.txt": "d6b51d1d2ae5c33b451b7ed994b48f1f4dc62b2272a5831e7fd418514a6bae89",
    "auxiliary/WordBreakProperty.txt": "72274cac1e6b919507db35655c3e175aa27274668a1ece95c28d2069f2ad9852",
    "DerivedCoreProperties.txt": "24c7fed1195c482faaefd5c1e7eb821c5ee1fb6de07ecdbaa64b56a99da22c08",
    "emoji/emoji-data.txt": "2cb2bb9455cda83e8481541ecf5b6dfda66a3bb89efa3fa7c5297eccf607b72b",
    "UnicodeData.txt": "2e1efc1dcb59c575eedf5ccae60f95229f706ee6d031835247d843c11d96470c",
    "DerivedNormalizationProps.txt": "71fd6a206a2c0cdd41feb6b7f656aa31091db45e9cedc926985d718397f9e488",
    "CaseFolding.txt": "ff8d8fefbf123574205085d6714c36149eb946d717a0c585c27f0f4ef58c4183",
    "Scripts.txt": "9f5e50d3abaee7d6ce09480f325c706f485ae3240912527e651954d2d6b035bf",
    "ScriptExtensions.txt": "ec2107e58825a1586acee8e0911ce18260394ac8b87e535ca325f1ccbeb06bc6",
    "NormalizationTest.txt": "5019ffd530751a741900c849c0e010332f142a3612234639bd200b82138a87db",
    "auxiliary/GraphemeBreakTest.txt": "e2d134d2c52919bace503ebb6a551c1855fe1a1faec18478c78fff254a1793ec",
    "auxiliary/WordBreakTest.txt": "1de23a75f37904abc7d206239ee8d34f8fdf0fb4ab32a7174dfbabbde25419b2",
}


def lines(name):
    if "UCD_DIR" in os.environ:
        data = (Path(os.environ["UCD_DIR"]) / name).read_bytes()
    else:
        data = subprocess.check_output([
            "curl", "--proto", "=https", "--fail", "--silent", "--show-error",
            "--location", "--retry", "3", "--max-time", "60", BASE + name,
        ])
    if hashlib.sha256(data).hexdigest() != SHA256[name]:
        raise ValueError(f"unexpected Unicode input: {name}")
    for line in data.decode("utf8").splitlines():
        row = line.partition("#")[0].strip()
        if row and not row.startswith("@"):
            yield row


def points(spec):
    fields = spec.split("..")
    return range(int(fields[0], 16), int(fields[-1], 16) + 1)


def selected(name, predicate):
    result = set()
    for line in lines(name):
        spec, prop, *_ = map(str.strip, line.split(";"))
        if predicate(prop):
            result.update(points(spec))
    return result


def ranges(points):
    for _, group in itertools.groupby(enumerate(sorted(points)), lambda p: p[1] - p[0]):
        start = end = next(group)[1]
        for _, end in group:
            pass
        yield f"{{{start:#x}, {end:#x}}}"


def parse(spec):
    return tuple(int(point, 16) for point in spec.split())


def quoted(seq):
    # Keep source ASCII, including characters outside the BMP.
    return '"' + ''.join(json.dumps(chr(c))[1:-1] if c <= 0xffff else f'\\U{c:08x}' for c in seq) + '"'


excluded = selected("DerivedNormalizationProps.txt", lambda v: v == "Full_Composition_Exclusion")
scripts = {"Han", "Hiragana", "Katakana", "Hangul", "Thai", "Lao", "Khmer", "Myanmar"}
marked = selected("Scripts.txt", lambda v: v in scripts)
aliases = {"Hani", "Hira", "Kana", "Hang", "Thai", "Laoo", "Khmr", "Mymr"}
marked |= selected("ScriptExtensions.txt", lambda v: bool(v) and set(v.split()) <= aliases)

letters_numbers = set()
classes, decompositions, pairs, folds = {}, {}, {}, {}
for row in lines("UnicodeData.txt"):
    code, name, category, ccc, _, decomp, *_ = row.split(";")
    cp = int(code, 16)
    if name.endswith(", First>"):
        first = cp
        continue
    if category[0] in "LN":
        letters_numbers.update(range(first if name.endswith(", Last>") else cp, cp + 1))
    if int(ccc):
        classes[cp] = int(ccc)
    if decomp:
        parts = parse(decomp.split(">")[-1])
        decompositions[cp] = parts
        if not decomp.startswith("<") and len(parts) == 2 and cp not in excluded:
            pairs[parts] = cp

for row in lines("CaseFolding.txt"):
    code, status, mapping, *_ = map(str.strip, row.split(";"))
    if status in ("C", "F"):
        folds[int(code, 16)] = parse(mapping)


def expand(c):
    if c not in decompositions:
        return (c,)
    return tuple(n for d in decompositions[c] for n in expand(d))


def table(name, entries):
    out.append("var " + name + "{")
    items = list(entries)
    for pos in range(0, len(items), 6):
        out.append(", ".join(items[pos:pos + 6]) + ",")
    out.append("}\n")


def break_properties(file, prefix, selector=None):
    entries = []
    for row in lines(file):
        spec, prop, *extra = map(str.strip, row.split(";"))
        if selector:
            if prop != selector:
                continue
            prop, = extra
        span = points(spec)
        entries.append((span.start, span.stop - 1, prefix + prop.replace("_", "")))
    entries.sort()
    if any(a[1] >= b[0] for a, b in zip(entries, entries[1:])):
        raise ValueError(f"overlapping property ranges in {file}")
    return entries


out = [
    "// Code generated by generate_unicode.py from Unicode 17.0.0. DO NOT EDIT.",
    "// See UNICODE-LICENSE.txt for the Unicode data license.",
    "package index\n",
]
properties = {
    "graphemeClasses": break_properties("auxiliary/GraphemeBreakProperty.txt", "gb"),
    "wordClasses": break_properties("auxiliary/WordBreakProperty.txt", "wb"),
    "conjunctClasses": break_properties("DerivedCoreProperties.txt", "incb", "InCB"),
}
out.append("const (\nbreakOther breakClass = iota")
out.extend(sorted({name for rows in properties.values() for _, _, name in rows}))
out.append(")\n")
for name, rows in properties.items():
    table(name + " = []classRange", (f"{{{a:#x}, {b:#x}, {k}}}" for a, b, k in rows))
table("extendedPictographic = []runeRange",
      ranges(selected("emoji/emoji-data.txt", lambda v: v == "Extended_Pictographic")))
table("lettersNumbers = []runeRange", ranges(letters_numbers))
table("segmented = []runeRange", ranges(marked & letters_numbers))
table("combiningClass = map[rune]uint8", (f"{c:#x}: {v}" for c, v in classes.items()))
table("decomposition = map[rune]string", (f"{c:#x}: {quoted(expand(c))}" for c in decompositions))
table("composition = map[[2]rune]rune", (f"{{{a:#x}, {b:#x}}}: {v:#x}" for (a, b), v in sorted(pairs.items())))
table("folding = map[rune]string", (f"{c:#x}: {quoted(v)}" for c, v in folds.items()))
formatted = subprocess.check_output(["gofmt"], input="\n".join(out).encode())
Path("unicode_tables.go").write_bytes(formatted)

# Preserve every vector, removing just comments and section headings.
Path("testdata").mkdir(exist_ok=True)
for name in SHA256:
    if name.endswith("Test.txt"):
        path = Path("testdata") / (Path(name).name + ".gz")
        with gzip.GzipFile(path, mode="wb", mtime=0) as stream:
            stream.write(("\n".join(lines(name)) + "\n").encode())
