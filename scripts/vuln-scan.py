#!/usr/bin/env python3
"""Reports published vulnerabilities (OSV, https://osv.dev) in what the backend builds.

For every backend module it lists the packages compiled into the service binary
(`go list -deps ./cmd/...`), asks OSV about each third-party module version and about
the Go standard library of the module's own toolchain, and then compares every
advisory's affected *package paths* with the packages that are really compiled in.

It is an import-level match, not symbol-level reachability as `govulncheck` does: a
hit means "this advisory is about a package the binary contains", not "the vulnerable
function is called". Advisories about a module that is built but whose affected
packages are not imported are shown only with --all.

Only module paths and versions (public information) leave this machine, in two POST
requests to api.osv.dev. Needs go and python3; no third-party Python package.

  scripts/vuln-scan.py          exit 1 when an advisory touches a compiled package
  scripts/vuln-scan.py --all    also list advisories whose packages are not compiled

An advisory that is accepted, with the reason, is listed in scripts/vuln-allowlist.txt
(one "GO-ID  reason" per line); it is still printed, marked "accepted", and does not fail.
"""
import json
import os
import re
import subprocess
import sys
import urllib.request

OSV = "https://api.osv.dev/v1"
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BACKEND = os.path.join(ROOT, "backend")
OWN = "github.com/melmut-42/ft_transcendence/"


def allowlist():
    accepted = {}
    path = os.path.join(ROOT, "scripts", "vuln-allowlist.txt")
    if os.path.exists(path):
        for line in open(path):
            line = line.strip()
            if line and not line.startswith("#"):
                vid, _, reason = line.partition(" ")
                accepted[vid] = reason.strip()
    return accepted


def modules():
    """The modules of backend/go.work, in order."""
    text = open(os.path.join(BACKEND, "go.work")).read()
    return [m for m in re.findall(r"^\s*\./(\S+)\s*$", text, re.M)]


def go(args, cwd):
    env = {**os.environ, "GOWORK": "off"}
    out = subprocess.run(["go", *args], cwd=cwd, env=env, capture_output=True, text=True)
    if out.returncode != 0:
        sys.exit(f"go {' '.join(args)} in {cwd}: {out.stderr.strip()}")
    return out.stdout


def compiled(module):
    """(third-party packages by (module, version), standard packages, go version)."""
    cwd = os.path.join(BACKEND, module)
    target = ["./..."] if module == "shared" else ["./cmd/..."]
    out = go(["list", "-deps", "-test=false", "-f", "{{.ImportPath}}|{{.Standard}}|{{with .Module}}{{.Path}}|{{.Version}}{{end}}"] + target, cwd)
    third, std = {}, set()
    for line in out.splitlines():
        parts = line.split("|")
        if parts[1] == "true":
            std.add(parts[0])
        elif len(parts) == 4 and parts[2] and parts[3] and not parts[2].startswith(OWN):
            third.setdefault((parts[2], parts[3]), set()).add(parts[0])
    version = go(["env", "GOVERSION"], cwd).strip().removeprefix("go")
    return third, std, version


def post(path, payload):
    req = urllib.request.Request(OSV + path, data=json.dumps(payload).encode(), headers={"Content-Type": "application/json"})
    return json.load(urllib.request.urlopen(req, timeout=60))


def main():
    show_all = "--all" in sys.argv[1:]
    third, std, versions = {}, set(), {}
    for module in modules():
        t, s, v = compiled(module)
        for key, pkgs in t.items():
            third.setdefault(key, set()).update(pkgs)
        std |= s
        versions[module] = v
    toolchains = sorted(set(versions.values()))
    keys = sorted(third) + [("stdlib", v) for v in toolchains]
    queries = [{"package": {"name": p, "ecosystem": "Go"}, "version": v} for p, v in keys]
    results = post("/querybatch", {"queries": queries})["results"]

    merged = {}  # (module, version, id) -> [summary, fixed, packages, compiled?]
    cache = {}
    for (name, version), result in zip(keys, results):
        compiled_here = std if name == "stdlib" else third[(name, version)]
        for vuln in result.get("vulns") or []:
            vid = vuln["id"]
            if not vid.startswith("GO-"):
                continue  # the GHSA entries are aliases of a GO- entry with the package paths
            detail = cache.setdefault(vid, json.load(urllib.request.urlopen(f"{OSV}/vulns/{vid}", timeout=60)))
            for affected in detail.get("affected", []):
                if affected.get("package", {}).get("name") != name:
                    continue
                paths = [i["path"] for i in affected.get("ecosystem_specific", {}).get("imports", [])]
                fixed = {e["fixed"] for r in affected.get("ranges", []) for e in r.get("events", []) if "fixed" in e}
                touched = [p for p in paths if p in compiled_here]
                entry = merged.setdefault((name, version, vid), [detail.get("summary", "")[:80], set(), set(), False])
                entry[1] |= fixed
                entry[2] |= set(touched or paths)
                entry[3] = entry[3] or bool(touched)

    accepted = allowlist()
    real = {k: v for k, v in merged.items() if v[3] and k[2] not in accepted}
    waived = {k: v for k, v in merged.items() if v[3] and k[2] in accepted}
    print(f"{len(third)} third-party modules and Go {', '.join(toolchains)} are compiled into the services")
    print(f"{len(real)} advisories touch a compiled package, {len(waived)} accepted, "
          f"{len(merged) - len(real) - len(waived)} concern packages that are not compiled")
    for (name, version, vid), (summary, fixed, pkgs, is_real) in sorted(merged.items()):
        mark = "*" if (name, version, vid) in real else ("=" if (name, version, vid) in waived else " ")
        if mark != " " or show_all:
            note = f"  accepted: {accepted[vid]}" if mark == "=" else ""
            print(f"  {mark} {name}@{version}  {vid}  {summary}  [fixed in {', '.join(sorted(fixed)) or '?'}]  {', '.join(sorted(pkgs)[:2])}{note}")
    if real:
        print("\n'*' = the advisory names a package that a service binary contains (import-level, not symbol-level).")
    return 1 if real else 0


if __name__ == "__main__":
    sys.exit(main())
