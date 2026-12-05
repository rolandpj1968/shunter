#!/usr/bin/env python3
"""Shunter's example rebase hook: a waiting line that no longer merges onto
trunk is rebased onto it, where git can do that alone, and pushed.

Shunter asks it for a waiting line whose line check found it in conflict
with trunk (PROTOCOL.md §5.2, I13; see [hooks.rebase] in
examples/shunter.toml):

  in:  {"dir", "remote", "trunk",
        "line": {"ID", "Changes": [{"ID", "Head"}, ...], "Upstream"}}
  out: {"heads": {"<change>": "<new head>", ...}} once the new heads are
       pushed, or {"conflict": "<what needs a person>"}

What it rebases is the line's own commits, each change onto the one before
it and the first onto trunk:

- A change whose commits already landed under other ids (its base landed by
  a rebase, so the change still carries the base's old commits) loses them:
  git drops a commit whose patch is already on trunk. A line stacked on a
  base (Upstream) is rebased from that base's head onto trunk only when
  every commit of the base is on trunk by its patch; a base that has not
  landed is a conflict, since the line would carry it.
- A conflict only in files the repository marks generated (a git attribute,
  by default merge=regenerate) takes the rebased side, then the configured
  command regenerates them from the sources as merged, as conflict.py does.
  Any other conflict needs a person: the rebase is abandoned, nothing is
  pushed, and the files are named.
- A merge commit in the line is never rebased (a rebase would flatten it).
  Nor is a line whose commits all turn out to be on trunk: it has nothing
  of its own left to push.

Each change's new head is pushed to the one branch on the remote whose head
is the change's head as Shunter holds it, with --force-with-lease on that
head, all in one atomic push: if anyone pushed in the meantime, nothing is
pushed. A change that no branch, or more than one, holds is a conflict.
Shunter records the new heads and checks the line again (I10): the push is
not a verdict.

The rebase runs in a temporary worktree of git_dir, never in its working
tree (Shunter's clone builds trains there meanwhile), and fetches without
moving any ref.

Configuration (JSON, --config FILE), every key optional:

  {"git_dir": "/var/lib/shunter/clone",   # default: the input's dir
   "work_dir": "/var/lib/shunter/rebase", # where the worktrees go; default: the system's temp dir
   "remote": "origin",                    # default: the input's remote
   "branches": "refs/heads/",             # the namespace a change's branch is found in
   "attribute": "merge", "value": "regenerate",
   "command": ["make", "generate"], "timeout": "10m",   # no command: a generated-file conflict needs a person
   "check": ["make", "check-fast"], "check_timeout": "10m",  # run at the last new head before the push
   "dry_run": false}                      # do everything but push; answer a conflict saying what it would push

Give the hook a committer identity in its env ([hooks.rebase] env), and the
same merge drivers as Shunter's clone ([git] env), so that the rebase
resolves what a train's build would.
"""

import os
import shutil
import subprocess
import sys
import tempfile

# Shunter runs a hook in its clone: never write __pycache__ beside it.
sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import shunterhooks as sh  # noqa: E402

# Every git call: no repository hooks, no automatic gc while Shunter's own
# git runs beside it, no editor.
GIT = ["-c", "core.hooksPath=/dev/null", "-c", "gc.auto=0", "-c", "maintenance.auto=false"]
ENV = {"GIT_EDITOR": "true", "GIT_SEQUENCE_EDITOR": "true"}
MAX_STOPS = 50


class Refused(Exception):
    """A conflict that needs a person: answered, nothing pushed."""


def g(cwd, *args, check=True):
    return sh.git(cwd, *(GIT + list(args)), check=check, env=ENV)


def ok(cwd, *args):
    e = dict(os.environ)
    e.update(ENV)
    e.update({"GIT_TERMINAL_PROMPT": "0", "LC_ALL": "C"})
    return subprocess.run(["git"] + GIT + list(args), cwd=cwd, env=e, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)


def short(h):
    return h[:12]


def has(d, h):
    return ok(d, "cat-file", "-e", h + "^{commit}").returncode == 0


def fetch(d, remote, heads):
    """Fetches the commits the clone lacks, moving no ref."""
    missing = [h for h in heads if h and not has(d, h)]
    if not missing:
        return
    p = ok(d, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", remote, *missing)
    for h in missing:
        if not has(d, h):
            raise Refused("could not fetch %s from %s: %s" % (short(h), remote, p.stdout.strip()[-300:]))


def branches(d, remote, namespace, changes):
    """The one branch on the remote at each change's head."""
    out = g(d, "ls-remote", remote, namespace + "*")
    at = {}
    for row in out.splitlines():
        sha, _, ref = row.partition("\t")
        if ref.startswith(namespace):
            at.setdefault(sha, []).append(ref)
    refs = {}
    for c in changes:
        found = at.get(c["head"], [])
        if len(found) != 1:
            raise Refused("change %s: %s at its head %s on %s, so there is no one branch to push to" % (
                c["id"], "no branch is" if not found else "%d branches are" % len(found), short(c["head"]), remote))
        refs[c["id"]] = found[0]
    return refs


def run(cmd, cwd, timeout, what):
    try:
        p = subprocess.run(cmd, cwd=cwd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                           stderr=subprocess.STDOUT, timeout=timeout, start_new_session=True)
    except (subprocess.TimeoutExpired, OSError) as e:
        raise Refused("%s failed: %s" % (what, e))
    if p.returncode != 0:
        tail = p.stdout.decode("utf-8", "replace").strip()[-600:]
        raise Refused("%s failed (exit %d): %s" % (what, p.returncode, tail))


def regenerate(wt, cfg, base, files):
    """Resolves a stop in generated files only, as conflict.py does."""
    attr, value = cfg.get("attribute", "merge"), cfg.get("value", "regenerate")
    gen = sh.marked(wt, attr, value, files)
    other = [f for f in files if f not in gen]
    if other:
        raise Refused("conflict in %s, not marked %s=%s: only generated files are rebased without a person" %
                      (" ".join(other), attr, value))
    cmd = cfg.get("command")
    if not cmd:
        raise Refused("conflict in generated files %s, and no regenerate command is configured" % " ".join(files))
    for f in files:
        if ok(wt, "cat-file", "-e", ":2:" + f).returncode == 0:
            g(wt, "checkout", "--ours", "--", f)
            g(wt, "add", "--", f)
        else:
            g(wt, "rm", "--quiet", "--force", "--", f)
    _, untracked_before = sh.dirty(wt)
    cmd = [sh.config_path(base, cmd[0]) if "/" in cmd[0] else cmd[0]] + list(cmd[1:])
    run(cmd, wt, sh.parse_duration(cfg.get("timeout"), 600), "regenerating " + " ".join(files))
    mod, new = sh.dirty(wt)
    new -= untracked_before
    keep = sh.marked(wt, attr, value, sorted(mod | new)) | set(files)
    _, undone = sh.keep_only(wt, mod, new, keep.__contains__)
    if undone:
        sh.log("rebase: the regenerate command changed files that are not generated; undone: %s" % " ".join(undone))
    left = g(wt, "diff", "--name-only", "--diff-filter=U")
    if left:
        raise Refused("still unmerged after regenerating: %s" % left.replace("\n", " "))
    sh.log("rebase: regenerated %s" % " ".join(sorted(files)))


def rebasing(wt):
    gd = g(wt, "rev-parse", "--git-dir")
    gd = gd if os.path.isabs(gd) else os.path.join(wt, gd)
    return os.path.isdir(os.path.join(gd, "rebase-merge")) or os.path.isdir(os.path.join(gd, "rebase-apply"))


def rebase(wt, cfg, base, change, onto, upstream):
    """Rebases change's commits after upstream onto onto; returns the new head."""
    g(wt, "checkout", "--quiet", "--detach", change["head"])
    p = ok(wt, "rebase", "--quiet", "--no-autosquash", "--no-update-refs", "--onto", onto, upstream)
    stops = 0
    while p.returncode != 0:
        if not rebasing(wt):
            raise Refused("git could not rebase change %s: %s" % (change["id"], p.stdout.strip()[-400:]))
        stops += 1
        if stops > MAX_STOPS:
            raise Refused("change %s: the rebase stopped more than %d times" % (change["id"], MAX_STOPS))
        files = [f for f in g(wt, "diff", "--name-only", "--diff-filter=U").splitlines() if f]
        if not files:
            raise Refused("change %s: the rebase stopped with nothing in conflict: %s" % (change["id"], p.stdout.strip()[-400:]))
        regenerate(wt, cfg, base, files)
        if ok(wt, "diff", "--cached", "--quiet").returncode == 0:
            # Regenerated to what is already there: the commit is empty.
            p = ok(wt, "rebase", "--skip")
        else:
            p = ok(wt, "rebase", "--continue")
    return g(wt, "rev-parse", "HEAD")


def main():
    cfg, base = sh.load_config(sys.argv)
    doc = sh.read_input()
    line = doc.get("line") or {}
    lid = sh.line_id(line)
    changes = sh.line_changes(line)
    trunk = doc.get("trunk", "")
    upstream = line.get("Upstream", line.get("upstream", "")) or ""
    d = sh.config_path(base, cfg.get("git_dir")) or doc.get("dir")
    remote = cfg.get("remote") or doc.get("remote") or "origin"
    if not changes or not trunk or not d:
        sh.answer({"conflict": "the rebase hook was given no line, trunk or clone"})
    if any(not c["head"] for c in changes):
        sh.answer({"conflict": "a change of line %s has no head" % lid})
    parent = sh.config_path(base, cfg.get("work_dir")) or None
    if parent:
        os.makedirs(parent, exist_ok=True)
    tmp = tempfile.mkdtemp(prefix="shunter-rebase-", dir=parent)
    wt = os.path.join(tmp, "wt")
    added = False
    try:
        fetch(d, remote, [trunk, upstream] + [c["head"] for c in changes])
        refs = branches(d, remote, cfg.get("branches", "refs/heads/"), changes)
        first = trunk
        if upstream:
            unlanded = [r for r in g(d, "cherry", trunk, upstream).splitlines() if r.startswith("+")]
            if unlanded:
                raise Refused("line %s is stacked on %s, whose commits are not all on trunk (%d are not): its base is rebased first" %
                              (lid, short(upstream), len(unlanded)))
            first = upstream
        merges = g(d, "rev-list", "--merges", first + ".." + changes[-1]["head"])
        if merges:
            raise Refused("line %s holds a merge commit (%s): a merge is never rebased" % (lid, short(merges.split()[0])))
        g(d, "worktree", "add", "--quiet", "--detach", wt, trunk)
        added = True
        new, onto, after = {}, trunk, first
        for c in changes:
            h = rebase(wt, cfg, base, c, onto, after)
            if h == onto:
                raise Refused("change %s has nothing of its own left on trunk: its commits are all there already" % c["id"])
            new[c["id"]] = h
            onto, after = h, c["head"]
        if all(new[c["id"]] == c["head"] for c in changes):
            raise Refused("the rebase moved no head: the line is on trunk already")
        if cfg.get("check"):
            chk = cfg["check"]
            chk = [sh.config_path(base, chk[0]) if "/" in chk[0] else chk[0]] + list(chk[1:])
            run(chk, wt, sh.parse_duration(cfg.get("check_timeout"), 600), "the check at %s" % short(onto))
        args = ["push", "--quiet", "--atomic", "--porcelain"]
        for c in changes:
            args.append("--force-with-lease=%s:%s" % (refs[c["id"]], c["head"]))
        args.append(remote)
        for c in changes:
            args.append("%s:%s" % (new[c["id"]], refs[c["id"]]))
        said = ", ".join("%s %s→%s (%s)" % (c["id"], short(c["head"]), short(new[c["id"]]), refs[c["id"]]) for c in changes)
        if cfg.get("dry_run"):
            sh.answer({"conflict": "dry run: would push " + said})
        p = ok(wt, *args)
        if p.returncode != 0:
            raise Refused("the push was refused, so nothing moved (was a branch pushed meanwhile?): %s" % p.stdout.strip()[-400:])
        sh.log("rebase: line %s rebased onto %s and pushed: %s" % (lid, short(trunk), said))
        sh.answer({"heads": new})
    except Refused as e:
        sh.log("rebase: line %s: %s" % (lid, e))
        sh.answer({"conflict": str(e)})
    except sh.GitError as e:
        sh.log("rebase: line %s: %s" % (lid, e))
        sh.answer({"conflict": "the rebase hook failed: %s" % e})
    finally:
        if added:
            if rebasing(wt):
                ok(wt, "rebase", "--abort")
            ok(d, "worktree", "remove", "--force", wt)
            ok(d, "worktree", "prune")
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    main()
