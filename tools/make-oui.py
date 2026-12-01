#!/usr/bin/env python3
"""Rebuild oui.txt.gz (MAC prefix -> vendor) from the oui-data npm package (IEEE MA-L list, BSD-2-Clause).

    npm pack oui-data && tar xzf oui-data-*.tgz && python3 tools/make-oui.py package/index.json
"""
import gzip, json, re, sys

SUFFIXES = re.compile(r"[,\s]+(inc\.?|incorporated|corp\.?|corporation|co\.?,?\s*ltd\.?|co\.?|ltd\.?|limited|llc|l\.l\.c\.|gmbh|ag|s\.?a\.?|b\.?v\.?|plc|pte\.?|pty\.?|technologies|technology|electronics|international|holdings?)$", re.I)

def clean(name):
    name = name.split("\n")[0].strip().strip(".,")
    for _ in range(4):
        new = SUFFIXES.sub("", name).strip().strip(".,")
        if new == name or not new:
            break
        name = new
    if name.isupper() and len(name) > 4:
        name = " ".join(w if len(w) <= 3 else w.capitalize() for w in name.split())
    return name

src = json.load(open(sys.argv[1]))
lines = sorted(f"{k.upper()}\t{clean(v)}" for k, v in src.items() if len(k) in (6, 7, 9))
with gzip.open("oui.txt.gz", "wt", encoding="utf-8", compresslevel=9) as f:
    f.write("\n".join(lines) + "\n")
print(len(lines), "prefixes")
