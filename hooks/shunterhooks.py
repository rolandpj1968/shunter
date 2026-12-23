"""Shared code of Shunter's example hooks: the JSON contract, git, durations,
and the blame rules that the pre-flight and blame hooks both use.

A hook reads one JSON document on stdin and answers one on stdout. Anything
else it prints goes to stderr, which Shunter keeps, bounded, for its log.
A hook that crashes, hangs or prints no JSON has said nothing: Shunter treats
that as no verdict, never as a charge against a line.

Standard library only, Python 3.8 or later.
"""

import fnmatch
import json
import os
import re
import subprocess
import sys
import time

__all__ = [
    "load_config", "read_input", "answer", "log", "git", "GitError",
    "parse_duration", "now", "line_id", "line_changes", "BlameRules",
]


def log(*args):
    """Writes to stderr: the hook's log, never its answer."""
    print(*args, file=sys.stderr, flush=True)


def load_config(argv, default=None):
    """Reads the JSON configuration named by --config PATH.

    Relative paths inside it are resolved against the file's directory by
    the hooks that use them (see config_path)."""
    path = None
    i = 1
    while i < len(argv):
        a = argv[i]
        if a == "--config" and i + 1 < len(argv):
            path = argv[i + 1]
            i += 2
            continue
        if a.startswith("--config="):
            path = a.split("=", 1)[1]
        i += 1
    if path is None:
        if default is None:
            raise SystemExit("usage: %s --config FILE.json" % argv[0])
        return dict(default), os.getcwd()
    with open(path) as f:
        cfg = json.load(f)
    return cfg, os.path.dirname(os.path.abspath(path))


def config_path(base, p):
    """Resolves p against the configuration's directory."""
    if not p:
        return p
    p = os.path.expanduser(p)
    return p if os.path.isabs(p) else os.path.join(base, p)


def read_input():
    return json.load(sys.stdin)


def answer(doc, code=0):
    """Prints the one JSON answer and exits."""
    sys.stdout.write(json.dumps(doc) + "\n")
    sys.stdout.flush()
    sys.exit(code)


def now():
    """The time, or SHUNTER_HOOK_NOW (seconds since the epoch) in tests."""
    v = os.environ.get("SHUNTER_HOOK_NOW")
    return float(v) if v else time.time()


_UNITS = {"ms": 0.001, "s": 1, "m": 60, "h": 3600}


def parse_duration(v, default=None):
    """'90s', '10m', '1h30m' or a number of seconds."""
    if v is None or v == "":
        return default
    if isinstance(v, (int, float)):
        return float(v)
    total, pos = 0.0, 0
    for m in re.finditer(r"(\d+(?:\.\d+)?)(ms|s|m|h)", v):
        if m.start() != pos:
            raise ValueError("duration %r" % v)
        total += float(m.group(1)) * _UNITS[m.group(2)]
        pos = m.end()
    if pos != len(v) or pos == 0:
        raise ValueError("duration %r" % v)
    return total


class GitError(Exception):
    pass


def git(cwd, *args, check=True, env=None):
    """Runs git and returns its stdout, stripped."""
    e = dict(os.environ)
    e.update({"GIT_TERMINAL_PROMPT": "0", "LC_ALL": "C"})
    if env:
        e.update(env)
    p = subprocess.run(["git"] + list(args), cwd=cwd, env=e,
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    if check and p.returncode != 0:
        raise GitError("git %s: exit %d: %s" % (" ".join(args), p.returncode, p.stderr.strip()[:500]))
    return p.stdout.strip()


def marked(d, attr, value, paths):
    """The paths whose git attribute attr has the value."""
    if not paths:
        return set()
    f = git(d, "check-attr", "-z", attr, "--", *paths).split("\0")
    return set(f[i] for i in range(0, len(f) - 2, 3) if f[i + 2] == value)


def dirty(d):
    """Paths whose work tree differs from the index, and untracked paths."""
    mod = git(d, "diff", "--name-only", "-z").split("\0")
    new = git(d, "ls-files", "--others", "--exclude-standard", "-z").split("\0")
    return set(x for x in mod if x), set(x for x in new if x)


def keep_only(d, mod, new, keep):
    """Stages the changed paths (mod, new) for which keep(path) is true and
    undoes the rest. Returns (staged, undone)."""
    staged, undone = [], []
    for path in sorted(mod | new):
        if keep(path):
            git(d, "add", "-A", "--", path)
            staged.append(path)
        elif path in new:
            git(d, "clean", "-fq", "--", path)
            undone.append(path)
        else:
            git(d, "checkout", "--", path)
            undone.append(path)
    return staged, undone


def line_id(line):
    """A line's id, in either spelling Shunter writes (Go's field name for
    the pre-flight's lines, "id" for blame's)."""
    return str(line.get("id", line.get("ID", "")))


def line_changes(line):
    out = []
    for c in line.get("changes", line.get("Changes", [])) or []:
        out.append({"id": str(c.get("ID", c.get("id", ""))), "head": c.get("Head", c.get("head", ""))})
    return out


# The default way to find a repository path in failure text: at least one
# slash and an extension, not part of a URL or an absolute path, with an
# optional :line. "./" is dropped.
DEFAULT_FILE = r"(?<![A-Za-z0-9_./:-])(?:\./)?((?:[A-Za-z0-9_.-]+/)+[A-Za-z0-9_.-]+\.[A-Za-z0-9]+)(?::\d+)?"
# A bare file name with a line number ("foo_test.go:88"), as test runners
# print the file of a failed assertion. Kept only when it is a test file.
DEFAULT_TEST_REF = r"(?<![A-Za-z0-9_./-])([A-Za-z0-9_.-]+\.[A-Za-z0-9]+):\d+"
# A randomised test that fails prints the seed that reproduces it, as
# NAME_SEED=value (or SEED=value).
DEFAULT_SEEDED = [r"\b(?:[A-Z][A-Z0-9_]*_)?SEED=\S+"]
DEFAULT_TEST_FILES = [r"_test\.go$", r"\.(spec|test)\.[cm]?[jt]sx?$", r"(^|/)test_[^/]+\.py$", r"_test\.py$"]

# A test runner's lines. A passing, skipped or started test's line, and the
# trace under it, never name a file: a log lists every test it ran, the
# passing ones too, and a line touching a passing test did not fail it.
# A failing test's line opens its failure, which runs on through the lines
# indented under it (the error, its trace, its stack frames).
_PASS_LINE = re.compile(r"^\s*(?:[✓✔]|ok\s|PASS\b|SKIP\b|--- (?:PASS|SKIP)\b|=== (?:RUN|PAUSE|CONT|NAME)\b|-\s+\d+\s+\[)")
_TEST_FAIL_LINE = re.compile(r"^\s*(?:[✘✗✖×]|FAIL\b|--- FAIL\b|\d+\) )")
# Among a test runner's lines, at column 0, an error or a compiler's
# "path:line" diagnostic is a failure too. These alone never make text a
# runner's: every failed Actions job ends in "##[error]Process completed",
# and a check that lists files (a formatter, a stale generated file) must
# still be read whole.
_ERROR_LINE = re.compile(r"^(?:##\[error\]|(?:error|Error|ERROR)\b"
                         r"|(?:\./)?(?:[A-Za-z0-9_.@-]+/)*[A-Za-z0-9_.@-]+\.[A-Za-z0-9]+[:(]\d+)")
# go test -v prints a test's messages between its "=== RUN" and its verdict.
_GO_STARTED = re.compile(r"^\s*=== (?:RUN|CONT)\b")
_GO_FAILED = re.compile(r"^\s*--- FAIL\b")
# The time stamp GitHub Actions puts before each line of a raw job log.
_STAMP = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z ?")


def failing_text(text):
    """The lines of a failure's text that tell a failing test: its own
    line, the lines indented under it, and, in go test -v, its messages
    above its verdict. Text that shows no test runner's line, passing or
    failing (a compiler's errors, a lint report, a formatter's list of
    files), is all failure: an error line alone doesn't make it a runner's."""
    lines = [_STAMP.sub("", x, count=1) for x in text.splitlines()]
    if not any(_PASS_LINE.match(x) or _TEST_FAIL_LINE.match(x) for x in lines):
        return text
    keep, run = [], None
    opener = None
    for x in lines:
        if not x.strip():
            continue
        indent = len(x.expandtabs(4)) - len(x.expandtabs(4).lstrip())
        if _TEST_FAIL_LINE.match(x) or _ERROR_LINE.match(x):
            if run and _GO_FAILED.match(x):
                keep.extend(run)
            run = None
            keep.append(x)
            opener = indent
        elif _PASS_LINE.match(x):
            run = [] if _GO_STARTED.match(x) else None
            opener = None
        elif opener is not None and indent > opener:
            keep.append(x)
        else:
            opener = None
            if run is not None:
                run.append(x)
    return "\n".join(keep)


class BlameRules:
    """The old queue's blame by line, generic.

    The failure text names things: files (a path with a slash and an
    extension), directories (from configured patterns, for example a test
    runner's "FAIL <package>" line; with "subdirs", everything under one),
    path prefixes (a "prefix" pattern, often with a fixed "path", for a
    failure that names no file), test files by name, and things a change's
    description says (a "description" pattern). Files and test files are
    read only from its failing lines (failing_text). Each line of the train
    touches files, and may carry its changes' descriptions. Then, in order:

    0. The most specific rule (PROTOCOL.md §5.6): a line is named when its
       description matches what a "description" pattern finds in the
       failure. If that names some lines, not every line of several, they
       are the blame, and the rules below aren't asked.
       Then the "added" patterns marked "first", the same way: if a line's
       added lines carry what they find (with "new", only names the base
       doesn't hold; with "adds", only where the added lines match that
       shape, such as a definition), and that names some lines, not every
       line of several,
       they are the blame, and the rules below aren't asked.
    1. A line is named when it touches a file the failure names, or a file
       under a prefix it names.
    2. For each directory the failure names: if the failure also names
       test files by name, the lines touching one of those test files in
       the directory; else the lines touching the directory's other files
       (the code the test exercises); else the lines touching any file in it.
       If the failure names no test file there, the lines touching any file
       in it. With "subdirs": "below", if no line touches the directory
       itself, the lines touching a directory below it.
       Also, a line whose added lines carry what an "added" pattern finds.
    3. If that names every line of a train of several, the narrower rule:
       a file the failure names that exactly one line touched names that
       line alone.
    4. If nothing above names a line, the "added" patterns marked
       "fallback" (with "new", only names the base doesn't hold).

    A result that names no line, or every line of several, is no blame:
    the failure goes to J1, whose default splits the train in halves by
    line (bisection by line). A stack is one line, so it is never split.
    """

    KINDS = ("file", "dir", "test", "prefix", "description", "added")

    def __init__(self, cfg):
        cfg = cfg or {}
        self.patterns = []
        self.subdirs = {}
        self.path_of = {}
        self.describes = []
        self.adds = []
        for p in cfg.get("patterns") or []:
            kind = p.get("kind", "file")
            if kind not in self.KINDS:
                raise ValueError("blame pattern %r: kind %r: one of %s" % (p.get("regex"), kind, ", ".join(self.KINDS)))
            rx = re.compile(p["regex"], re.M)
            if kind == "added":
                # The failure names text (the group, or each "tokens" match
                # in it); a line whose added lines carry it is named.
                # "first": asked before rules 1-4, like a description rule.
                # "fallback": only when no other rule names a line. "new":
                # pathspecs at the base; only text absent there counts.
                if p.get("first") and p.get("fallback"):
                    raise ValueError("blame pattern %r: \"first\" and \"fallback\": one or neither" % p["regex"])
                tier = "first" if p.get("first") else "fallback" if p.get("fallback") else ""
                tokens = re.compile(p["tokens"]) if p.get("tokens") else None
                # "adds": a regex the added lines must match, "{}" standing
                # for the name, escaped (a definition, not a mere use);
                # without it, carrying the name anywhere is enough.
                adds = p.get("adds")
                if adds is not None:
                    if "{}" not in adds:
                        raise ValueError("blame pattern %r: \"adds\" has no {} for the name" % p["regex"])
                    re.compile(adds.replace("{}", "name"), re.M)
                self.adds.append((rx, int(p.get("group", 1 if rx.groups else 0)), tokens,
                                  tier, p.get("new"), adds))
                continue
            if kind == "description":
                # The failure names something ({} in "describes", from the
                # regex's group); a line whose description matches is named.
                self.describes.append((rx, int(p.get("group", 1)), p.get("describes", "{}")))
                continue
            # A pattern with a fixed "path" names that path whenever it
            # matches, for failures that name no file (a count below its
            # floor names the directory the count is of).
            group = int(p.get("group", 1 if rx.groups else 0))
            self.patterns.append((rx, kind, group, p.get("strip", ""), p.get("suffix", "")))
            if p.get("path"):
                self.path_of[rx.pattern] = p["path"]
            if kind == "dir" and p.get("subdirs"):
                sub = p["subdirs"]
                if sub not in (True, "below"):
                    raise ValueError("blame pattern %r: subdirs %r: true or \"below\"" % (p["regex"], sub))
                self.subdirs[rx.pattern] = sub
        if cfg.get("default_patterns", True):
            self.patterns.append((re.compile(DEFAULT_FILE, re.M), "file", 1, "", ""))
            self.patterns.append((re.compile(DEFAULT_TEST_REF, re.M), "test", 1, "", ""))
        self.test_files = [re.compile(x) for x in (cfg.get("test_files") or DEFAULT_TEST_FILES)]
        self.flaky = [re.compile(x, re.M) for x in cfg.get("flaky") or []]
        self.deterministic = [re.compile(x, re.M) for x in cfg.get("deterministic") or []]
        self.timing = [re.compile(x, re.M) for x in cfg.get("timing") or []]
        seeded = cfg.get("seeded")
        self.seeded = [re.compile(x, re.M) for x in (DEFAULT_SEEDED if seeded is None else seeded)]

    def is_test(self, path):
        return any(r.search(path) for r in self.test_files)

    def refs(self, text):
        """The files, directories (each with whether its subdirectories
        count), path prefixes and test-file names a failure names. Files
        and test files are read only from its failing lines (failing_text)."""
        files, dirs, tests, prefixes = set(), set(), set(), set()
        failing = failing_text(text)
        for rx, kind, group, strip, suffix in self.patterns:
            for m in rx.finditer(failing if kind in ("file", "test") else text):
                v = self.path_of.get(rx.pattern) or m.group(group)
                if not v:
                    continue
                if strip and v.startswith(strip):
                    v = v[len(strip):]
                v = v.strip("/") + suffix
                if kind == "prefix":
                    prefixes.add(v)
                elif kind == "dir":
                    dirs.add((v, self.subdirs.get(rx.pattern, False)))
                elif kind == "test":
                    if self.is_test(v):
                        tests.add(os.path.basename(v))
                else:
                    files.add(v)
                    if self.is_test(v):
                        tests.add(os.path.basename(v))
        return files, dirs, tests, prefixes

    def described(self, text, order, texts_of):
        """The lines whose description matches what the failure names, by
        the "description" patterns: the most specific rule (§5.6), a rule a
        change's description breaks. Returns (named, why)."""
        named, why = [], []
        for rx, group, tmpl in self.describes:
            for m in rx.finditer(text):
                v = m.group(group)
                if not v:
                    continue
                want = re.compile(tmpl.replace("{}", re.escape(v)), re.I | re.M)
                for lid in order:
                    if want.search(texts_of.get(lid) or "") and lid not in named:
                        named.append(lid)
                        why.append("line %s: its description matches %r, which the failure names" % (lid, v))
        return named, why

    def seeds(self, text):
        """The seeds the failure names, in order, each once."""
        out = []
        for r in self.seeded:
            for m in r.finditer(text):
                if m.group(0) not in out:
                    out.append(m.group(0))
        return out

    def kind(self, text):
        """flaky or deterministic. A failure that names a seed is
        deterministic, whatever else it shows (PROTOCOL.md §5.5): a rerun
        draws another seed, and its pass says nothing about this one. Else,
        as the old queue judged a failure: a timing pattern makes it flaky;
        else a deterministic pattern makes it deterministic; else a flaky
        pattern makes it flaky."""
        if self.seeds(text):
            return "deterministic"
        if any(r.search(text) for r in self.timing):
            return "flaky"
        if any(r.search(text) for r in self.deterministic):
            return "deterministic"
        if any(r.search(text) for r in self.flaky):
            return "flaky"
        return "deterministic"

    def wants_added(self):
        """Whether any rule reads the lines' added lines."""
        return bool(self.adds)

    def adding(self, text, order, added_of, is_new, tier):
        """(line, why) for each line whose added lines carry text an
        "added" pattern finds in the failure, of the given tier ("first",
        "fallback", or "" for rule 1). is_new(name, pathspecs) says that
        the base doesn't hold it."""
        out = []
        for rx, group, tokens, t, new, adds in self.adds:
            if t != tier or not added_of:
                continue
            names = []
            for m in rx.finditer(text):
                v = (m.group(group) or "").strip()
                for n in (tokens.findall(v) if tokens else [v]):
                    if n and n not in names:
                        names.append(n)
            if new is not None and is_new is not None:
                names = [n for n in names if is_new(n, new)]
            shapes = [(n, re.compile(adds.replace("{}", re.escape(n)), re.M)) for n in names] if adds is not None else None
            for lid in order:
                body = added_of.get(lid) or ""
                if shapes is None:
                    hit = [n for n in names if n in body]
                else:
                    hit = [n for n, s in shapes if s.search(body)]
                if hit:
                    out.append((lid, "adds %s, which the failure names%s" %
                                (", ".join(repr(h) for h in hit[:4]), " (new in the train)" if new is not None else "")))
        return out

    def blame(self, text, order, files_of, texts_of=None, added_of=None, is_new=None):
        """order is the train's line ids in queue order; files_of maps each
        to the set of files it touches, and texts_of, optionally, to its
        changes' descriptions. added_of, optionally, maps each line to its
        added lines, and is_new(name, pathspecs) says that the base doesn't
        hold a name. Returns (blamed, why).

        "added" patterns: a line whose added lines carry what the failure
        names is named with rule 1; a "first" one is asked after the
        description rule, before rule 1, and decides when it names some
        lines; a "fallback" one is asked only when no other rule names a
        line."""
        if texts_of:
            hit, why = self.described(text, order, texts_of)
            if hit and not (len(order) > 1 and len(hit) == len(order)):
                return [lid for lid in order if lid in hit], why
        first = self.adding(text, order, added_of, is_new, tier="first")
        hit = set(lid for lid, _ in first)
        if hit and not (len(order) > 1 and len(hit) == len(order)):
            return [lid for lid in order if lid in hit], ["line %s: %s" % (lid, r) for lid, r in first]
        files, dirs, tests, prefixes = self.refs(text)
        named, why = [], []

        def add(lid, reason):
            if lid not in named:
                named.append(lid)
            why.append("line %s: %s" % (lid, reason))

        for lid in order:
            for f in sorted(files_of.get(lid, ())):
                if f in files:
                    add(lid, "touches %s, which the failure names" % f)
                    break
        for p in sorted(prefixes):
            for lid in order:
                hit = sorted(f for f in files_of.get(lid, ()) if f == p or f.startswith(p + "/"))
                if hit:
                    add(lid, "touches %s, under %s, which the failure names" % (hit[0], p))
        for d, sub in sorted(dirs, key=lambda x: (x[0], str(x[1]))):
            def within(f):
                return os.path.dirname(f) == d or (sub is True and f.startswith(d + "/"))

            def touching(pred):
                return [lid for lid in order if any(within(f) and pred(f) for f in files_of.get(lid, ()))]
            if tests:
                t1 = touching(lambda f: os.path.basename(f) in tests and self.is_test(f))
                t2 = touching(lambda f: not self.is_test(f))
                t3 = touching(lambda f: True)
                hit, rule = (t1, "touches the failing test's file in %s" % d) if t1 else \
                    (t2, "touches %s's code, not its failing test's file" % d) if t2 else \
                    (t3, "touches a file of %s" % d)
            else:
                hit, rule = touching(lambda f: True), "touches a file of %s" % d
            if not hit and sub == "below":
                # The last tier: what the directory's code reads from below
                # it (data, wording, golden inputs).
                hit = [lid for lid in order if any(f.startswith(d + "/") for f in files_of.get(lid, ()))]
                rule = "touches a directory below %s, and no line touches %s itself" % (d, d)
            for lid in hit:
                add(lid, rule)
        for lid, reason in self.adding(text, order, added_of, is_new, tier=""):
            add(lid, reason)
        if not named:
            for lid, reason in self.adding(text, order, added_of, is_new, tier="fallback"):
                add(lid, reason)
        if len(order) > 1 and len(named) == len(order):
            only = []
            for f in sorted(files):
                who = [lid for lid in order if f in files_of.get(lid, ())]
                if len(who) == 1 and who[0] not in only:
                    only.append(who[0])
                    why.append("line %s alone touches %s, which the failure names" % (who[0], f))
            if only and len(only) < len(order):
                return [lid for lid in order if lid in only], why
        if not named:
            return [], ["the failure names no file, directory or description of a line of the train"]
        if len(order) > 1 and len(named) == len(order):
            return [], why + ["blame names every line: no blame (J1 splits the train by line)"]
        return [lid for lid in order if lid in named], why


def files_between(cwd, a, b):
    """The files that differ between two commits."""
    out = git(cwd, "diff", "--name-only", "--no-renames", a, b)
    return set(x for x in out.splitlines() if x)


def added_between(cwd, a, b):
    """The lines added from one commit to another, each with its "+"."""
    out = git(cwd, "diff", "-U0", "--no-color", "--no-renames", a, b)
    return "\n".join(x for x in out.splitlines() if x.startswith("+") and not x.startswith("+++"))


def absent_at(cwd, rev, name, pathspecs):
    """Whether no file at rev that the pathspecs take holds name as a word."""
    p = subprocess.run(["git", "grep", "-q", "-w", "-F", "-e", name, rev, "--"] + list(pathspecs or []),
                       cwd=cwd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if p.returncode > 1:
        raise GitError("git grep %s at %s: exit %d" % (name, rev, p.returncode))
    return p.returncode == 1


def added_of_tips(cwd, base, order, tips):
    """Each line's added lines in the train: the difference from the tip before."""
    out, prev = {}, base
    for lid in order:
        out[lid] = added_between(cwd, prev, tips[lid])
        prev = tips[lid]
    return out


def files_of_tips(cwd, base, order, tips):
    """Each line's files in the train: the difference from the tip before."""
    out, prev = {}, base
    for lid in order:
        tip = tips.get(lid)
        if not tip:
            raise GitError("no tip for line %s" % lid)
        out[lid] = files_between(cwd, prev, tip)
        prev = tip
    return out


# The failing units of a failure, for the probe (docs/blame-probe.md §3):
# the smallest things that failed and can be run again alone. Shunter never
# reads a unit: the blame hook answers each as a JSON string, and the probe
# runner (probe.py) reads it back. hooks/README.md, "The probe", has the
# formats and the configuration.

_GO_FAIL = re.compile(r"^\s*--- FAIL: (\S+)")
_GO_PKG = re.compile(r"^FAIL\s+(\S+)(?:\s+(\[[a-z ]+ failed\]|\(cached\)|[\d.]+s))?\s*$")
_GO_BUILD = re.compile(r"^(?:#\s+\S+|\S+\.go:\d+:\d+: |vet: )")
_PW_SUMMARY = re.compile(r"^\s*(\d+) (failed|flaky|passed|skipped|interrupted|did not run)\b")
_PW_ENTRY = re.compile(r"^\s+\[([^\]]+)\] › (\S+?):(\d+):\d+ › (.+?)\s*$")
_PW_CROSS = re.compile(r"^\s*[✘✗✖×]\s+\d*\s*\[([^\]]+)\] › (\S+?):(\d+):\d+ › (.+?)(?:\s+\(retry #\d+\))?(?:\s+\([\d.]+m?s\))?\s*$")
_PW_TICK = re.compile(r"^\s*[✓✔]\s+\d*\s*\[([^\]]+)\] › (\S+?):(\d+):\d+ › ")


def _package(cfg, p):
    mod = (cfg.get("go_module") or "").rstrip("/")
    if mod and (p == mod or p.startswith(mod + "/")):
        return "./" + p[len(mod):].lstrip("/") if p != mod else "."
    return p


def _go_json(line):
    if not (line.startswith("{") and '"Action"' in line):
        return None
    try:
        d = json.loads(line)
    except ValueError:
        return None
    return d if isinstance(d, dict) else None


def _playwright_json(doc, out, job):
    """Failed specs of a Playwright JSON report: every try failed."""
    def walk(suite, file):
        file = suite.get("file") or file
        for spec in suite.get("specs") or []:
            for t in spec.get("tests") or []:
                if t.get("status") in ("unexpected",) or (t.get("status") is None and spec.get("ok") is False):
                    out[("pw", spec.get("file") or file, spec.get("title", ""), t.get("projectName", ""))] = job
        for s in suite.get("suites") or []:
            walk(s, file)
    for s in doc.get("suites") or []:
        walk(s, s.get("file", ""))


def failing_units(text, cfg, seeds=()):
    """The units of a failure's text, each a JSON string, in the order
    found. Empty when nothing that failed can be run again alone."""
    cfg = cfg or {}
    header = re.compile(cfg["job_header"]) if cfg.get("job_header") else None
    job = ""
    tests = {}     # (job, package) -> [top-level test names]
    whole = {}     # (job, package) -> True: failed with no test named
    built = set()  # (job, package): a build or vet failure
    pending = []   # failed tests seen since the last package line
    build_seen = False
    pw = {}        # ("pw", file, title, project) -> job
    pw_cross, pw_ok = {}, set()
    section = None
    for raw in text.splitlines():
        x = _STAMP.sub("", raw, count=1)
        if header:
            m = header.match(x.strip())
            if m:
                job, pending, build_seen, section = m.group(1), [], False, None
                continue
        d = _go_json(x.strip())
        if d is not None:
            pkg = d.get("Package") or d.get("ImportPath") or ""
            act = d.get("Action")
            if act == "build-fail" or (act == "output" and "[build failed]" in (d.get("Output") or "")):
                built.add((job, pkg.split(" ")[0]))
            elif act == "fail" and d.get("Test"):
                top = d["Test"].split("/")[0]
                if top not in tests.setdefault((job, pkg), []):
                    tests[(job, pkg)].append(top)
            elif act == "fail" and pkg:
                whole[(job, pkg)] = True
            continue
        if x.lstrip().startswith('{"config"') or x.lstrip().startswith('{"suites"'):
            try:
                _playwright_json(json.loads(x), pw, job)
                continue
            except ValueError:
                pass
        m = _GO_FAIL.match(x)
        if m:
            top = m.group(1).split("/")[0]
            if top not in pending:
                pending.append(top)
            continue
        if _GO_BUILD.match(x):
            build_seen = True
        m = _GO_PKG.match(x)
        if m and m.group(1) not in ("", "FAIL"):
            pkg, note = m.group(1), m.group(2) or ""
            if "failed]" in note and "setup" not in note:
                built.add((job, pkg))
            elif pending:
                for t in pending:
                    if t not in tests.setdefault((job, pkg), []):
                        tests[(job, pkg)].append(t)
            elif build_seen:
                built.add((job, pkg))
            else:
                whole[(job, pkg)] = True
            pending, build_seen = [], False
            continue
        m = _PW_SUMMARY.match(x)
        if m:
            section = m.group(2)
            continue
        m = _PW_ENTRY.match(x)
        if m and section:
            if section == "failed":
                pw[("pw", m.group(2), m.group(4), m.group(1))] = job
            continue
        if x.strip():
            section = None
        m = _PW_CROSS.match(x)
        if m:
            pw_cross[(m.group(2), m.group(3), m.group(1))] = (m.group(4), job)
        m = _PW_TICK.match(x)
        if m:
            pw_ok.add((m.group(2), m.group(3), m.group(1)))
    if not pw:
        # No summary: a spec is failed when no try of it passed.
        for (f, line, project), (title, j) in pw_cross.items():
            if (f, line, project) not in pw_ok:
                pw[("pw", f, title, project)] = j
    max_units = int(cfg.get("max_units", 10))
    units = []

    def add(u, j):
        if j:
            u["job"] = j
            for glob, v in (cfg.get("variants") or {}).items():
                if fnmatch.fnmatchcase(j, glob):
                    if v.get("flags"):
                        u["flags"] = list(v["flags"])
                    if v.get("env"):
                        u.setdefault("env", {}).update(v["env"])
        for s in seeds:
            k, _, v = s.partition("=")
            u.setdefault("env", {})[k] = v
        s = json.dumps(u, sort_keys=True, ensure_ascii=False)
        if s not in units:
            units.append(s)

    packages = set()
    for (j, pkg), names in tests.items():
        if (j, pkg) in built:
            continue
        packages.add(pkg)
        u = {"kind": "go", "package": _package(cfg, pkg)}
        if len(names) > max_units:
            u["whole"] = True
        else:
            u["tests"] = names
        add(u, j)
    for (j, pkg) in whole:
        if (j, pkg) in built or (j, pkg) in tests:
            continue
        packages.add(pkg)
        add({"kind": "go", "package": _package(cfg, pkg), "whole": True}, j)
    files = {}
    for (_, f, title, project), j in pw.items():
        files.setdefault((j, f, project), []).append(title)
    for (j, f, project), titles in files.items():
        packages.add(f)
        if len(titles) > max_units:
            add({"kind": "playwright", "file": f, "project": project, "whole": True}, j)
            continue
        for title in titles:
            add({"kind": "playwright", "file": f, "title": title.split(" › ")[-1], "project": project}, j)
    if len(packages) > int(cfg.get("max_packages", 5)):
        return []
    return units


_WEAK = (("'s code, not its failing test's file", "dir-code"),
         ("touches a file of ", "dir-any"),
         ("touches a directory below ", "dir-below"))


def rule_of(reasons):
    """The name of the rule that named a line, from blame's reasons for it:
    an overlap rule's name only when no stronger rule named it too."""
    weak = ""
    for r in reasons:
        for needle, name in _WEAK:
            if needle in r:
                weak = weak or name
                break
        else:
            if "its description matches" in r:
                return "description"
            if "adds " in r:
                return "added"
            if "touches the failing test's file" in r:
                return "test-file"
            if ", under " in r:
                return "prefix"
            return "file"
    return weak or "file"


def blame_rule_names(blamed, why):
    """The rule that named each blamed line (rule_of)."""
    out = {}
    for lid in blamed:
        mine = [w for w in why if w.startswith("line %s: " % lid) or w.startswith("line %s alone" % lid)]
        out[lid] = rule_of(mine)
    return out
