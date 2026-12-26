#!/usr/bin/env python3
"""Shunter's example probe runner (docs/blame-probe.md): runs a failure's
units on one tree, for the line-check worker's `probe_command`.

  in:  {"train", "run", "trunk", "head", "all", "wide",
        "lines": [{"id", "heads": [...]}], "units": ["<JSON>", ...]}
  out: {"verdict": "pass" | "fail" | "unbuildable" | "infra",
        "reason": "...", "log": "<the run's log file>"}

The tree is trunk with each line's last head merged onto it, in order, in
a worktree of `git_dir` that is removed afterwards; "all" is the train's
own head, checked out as it is. A line that does not merge is
"unbuildable": Shunter then searches by the train's prefixes.

A unit is what the blame hook named (shunterhooks.failing_units). `runners` gives the
command for each kind, with {package}, {run}, {file}, {title}, {project}
filled in; a unit's own "flags" are appended and its "env" set. A focused
recheck (PROTOCOL.md §5.4) also sends units of kind "job", a failed CI job
no other unit names: {job} is its whole name ("e2e (9)"), {name} the job
without its shard ("e2e") and {shard} the shard ("9", or empty), for a
runner such as ["./ci-shard", "{name}", "{shard}"]. A focused recheck's
job carries "focused": true, "line" and "heads", and the tree is the line
alone on trunk. With
"wide", `wide_runners` are used: the unit's whole package, or its spec's
whole file. A unit passes when its command exits 0. The tree fails when
any unit fails; it is "infra" when a command can't start, runs past
`unit_timeout`, or exits non-zero with output that says it could not run
in this tree (a package or spec not there, no test matched: NOT_RUN, or
the regular expressions of "not_run"): no verdict, never a failure.

Configuration (JSON, --config FILE):

  {"git_dir": "/var/lib/shunter/probe-clone", "fetch": ["origin"],
   "worktrees": "/var/lib/shunter/probe-trees", "log_dir": "/var/log/shunter/probes",
   "setup": ["./probe-setup"],             # optional, run in the tree first
   "runners": {"go": ["go", "test", "{package}", "-run", "{run}", "-count=1"],
               "playwright": ["npx", "playwright", "test", "{file}", "--grep", "{title}",
                              "--project", "{project}"]},
   "wide_runners": {"go": ["go", "test", "{package}", "-count=1"],
                    "playwright": ["npx", "playwright", "test", "{file}", "--project", "{project}"]},
   "unit_timeout": "6m", "whole_timeout": "13m"}
"""

import json
import os
import re
import subprocess
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import shunterhooks as sh  # noqa: E402


def command(cfg, job, u):
    """The argv for one unit, or None when no runner is configured."""
    wide = job.get("wide") or u.get("whole")
    table = cfg.get("wide_runners" if wide else "runners") or {}
    tmpl = table.get(u.get("kind", ""))
    if not tmpl:
        return None
    fill = {"package": u.get("package", ""), "file": u.get("file", ""), "project": u.get("project", ""),
            "title": re.escape(u.get("title", "")),
            "run": "^(%s)$" % "|".join(re.escape(t) for t in u.get("tests") or []),
            "job": u.get("job", ""), "name": u.get("name", ""), "shard": u.get("shard", "")}
    argv = [a.format(**fill) for a in tmpl]
    return argv + list(u.get("flags") or [])


# Output by which a unit that exits non-zero could not run at all, rather
# than failed: its package or spec is not in this tree, or it matched no
# test. Read as a failure, trunk alone would "fail" and the probe would
# report a trunk fault; it is no verdict instead.
NOT_RUN = [r"no Go files in", r"matched no packages", r"cannot find package", r"no required module provides package",
           r"directory not found", r"is not in std", r"No tests found"]


def not_run(cfg, log_path, start):
    """Whether the unit's output, from start in the log, says it could not run."""
    with open(log_path, "rb") as f:
        f.seek(start)
        out = f.read()[-65536:].decode("utf-8", "replace")
    return any(re.search(p, out) for p in cfg.get("not_run") or NOT_RUN)


def build(cfg, base, job, tree, log):
    """Checks the tree out; returns "" or why it can't be built."""
    gd = sh.config_path(base, cfg["git_dir"])
    want = [job["trunk"]] + [l["heads"][-1] for l in job.get("lines") or []]
    if job.get("all") and job.get("head"):
        want = [job["head"]]
    for remote in cfg.get("fetch") or []:
        for h in want:
            sh.git(gd, "fetch", "--quiet", "--no-tags", remote, h, check=False)
    sh.git(gd, "worktree", "add", "--detach", "--force", tree, want[0])
    for l, h in zip(job.get("lines") or [], want[1:]):
        p = subprocess.run(["git", "-c", "user.name=shunter-probe", "-c", "user.email=probe@invalid", "merge", "--no-edit", "-q", h],
                           cwd=tree, stdout=log, stderr=log)
        if p.returncode != 0:
            return "line %s does not merge onto the lines before it" % l["id"]
    return ""


def main():
    cfg, base = sh.load_config(sys.argv)
    job = sh.read_input()
    name = "%s-%s" % (job["train"], job["run"])
    log_dir = sh.config_path(base, cfg.get("log_dir", "."))
    os.makedirs(log_dir, exist_ok=True)
    log_path = os.path.join(log_dir, "probe-%s.log" % name)
    tree = os.path.join(sh.config_path(base, cfg["worktrees"]), name)
    gd = sh.config_path(base, cfg["git_dir"])
    failed, verdict, reason = [], "pass", ""
    with open(log_path, "wb") as log:
        try:
            why = build(cfg, base, job, tree, log)
            if why:
                verdict, reason = "unbuildable", why
            elif cfg.get("setup") and subprocess.run(cfg["setup"], cwd=tree, stdout=log, stderr=log).returncode != 0:
                verdict, reason = "infra", "the tree's setup failed"
            else:
                for raw in job.get("units") or []:
                    u = json.loads(raw)
                    argv = command(cfg, job, u)
                    if argv is None:
                        verdict, reason = "infra", "no runner for a unit of kind %r" % u.get("kind")
                        break
                    wide = job.get("wide") or u.get("whole")
                    timeout = sh.parse_duration(cfg.get("whole_timeout" if wide else "unit_timeout"), 780 if wide else 360)
                    log.write(("\n== probe: %s\n" % " ".join(argv)).encode())
                    log.flush()
                    start = log.tell()
                    env = dict(os.environ)
                    env.update({k: str(v) for k, v in (u.get("env") or {}).items()})
                    try:
                        code = subprocess.run(argv, cwd=tree, env=env, stdin=subprocess.DEVNULL, stdout=log, stderr=log,
                                              timeout=timeout).returncode
                    except subprocess.TimeoutExpired:
                        verdict, reason = "infra", "a unit ran past its timeout (%ds): %s" % (int(timeout), raw)
                        break
                    if code != 0 and not_run(cfg, log_path, start):
                        verdict, reason = "infra", "a unit could not run in this tree: %s" % raw
                        break
                    if code != 0:
                        failed.append(u.get("package") or u.get("file") or raw)
        except (sh.GitError, OSError, ValueError, KeyError) as e:
            verdict, reason = "infra", "the probe could not run: %s" % e
        finally:
            sh.git(gd, "worktree", "remove", "--force", tree, check=False)
    if verdict == "pass" and failed:
        verdict, reason = "fail", "fails: " + ", ".join(failed)
    sh.answer({"verdict": verdict, "reason": reason, "log": log_path})


if __name__ == "__main__":
    main()
