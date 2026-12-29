#!/usr/bin/python3 -I
# Worker supplies the pinned release and findings after rehearsal and a freeze.
# Run from a local herdr pane with explicit plugin state and config directories.
import ctypes, fcntl, hashlib, json, os, re, shutil, signal
import sqlite3 as sql, subprocess, sys, tarfile, tempfile, termios, time
from contextlib import closing, suppress
from pathlib import Path

os.umask(0o077)
repo = "abanna/herdr-agentisan"
plugin = "nerdsrun.agentisan"
asset = "herdr-agentisan_linux_amd64.tar.gz"
binary = "bin/herdr-agentisan"
base = Path.home() / ".local/share/herdr-agentisan"
pending = base / "needs-attention"
exclusive = fcntl.LOCK_EX | fcntl.LOCK_NB

def run(*cmd):
    return subprocess.check_output(cmd, text=True, timeout=120, start_new_session=True, stderr=subprocess.PIPE)

def read(*cmd):
    return json.loads(run(*cmd))

def require(ok, message):
    if not ok:
        raise RuntimeError(message)

def linked():
    plugins = read(os.environ["HERDR_BIN_PATH"], "plugin", "list", "--json")["result"]["plugins"]
    root, = [Path(p["plugin_root"]) for p in plugins if p["plugin_id"] == plugin and p["enabled"]]
    return root, read(root / binary, "version", "--json")

def status(info, on, candidate=False):
    state = {True: "on", False: "off (no health reply)", None: "still answering. Stop may be in progress. Recheck"}[on]
    restart = "" if on else f"\nherdr plugin action invoke daemon-restart --plugin {plugin}"
    warning = " This retries the new version from the failed install." if candidate and not on else ""
    return f"Message service: {state}. Linked {info['version']} ({info['commit'][:12]}).{warning}{restart}"

def health(root):
    with suppress(subprocess.CalledProcessError, ValueError):
        return read(root / binary, "daemon", "health", "--json")
    return {}

def activate(root, expected):
    run(herdr, "plugin", "link", root)
    run(herdr, "plugin", "action", "invoke", "daemon-restart", "--plugin", plugin)
    for _ in range(40):
        if expected.items() <= health(root).items():
            return
        time.sleep(1)
    raise TimeoutError("Daemon did not confirm the expected build")

# Keep the original columns across additive migrations. Fail closed on missing data.
columns = {}
def snapshot(dest=None):
    if dest:
        with closing(sql.connect(db.as_uri() + "?mode=ro", uri=True)) as src, closing(sql.connect(dest)) as copy:
            src.backup(copy)
    with closing(sql.connect((dest or db).as_uri() + "?mode=ro", uri=True)) as con:
        con.execute("BEGIN")
        require(con.execute("pragma integrity_check").fetchone() == ("ok",), "Damaged state.db")
        rows = set()
        for table in "messages handoffs workers board_posts board_marks send_origins".split():
            names = columns.setdefault(table, [f"[{c[1]}]" for c in con.execute(f"PRAGMA table_info({table})")])
            rows.update((table, *r) for r in con.execute(f"SELECT {','.join(names)} FROM {table}"))
        return rows

def switch():
    cold = backup / "cold.db"
    run(old / binary, "daemon", "stop")
    try:
        require(snapshot(cold) == before, "Activity before stop. Repeat the worker check")
    except Exception as error:
        activate(old, start)
        return error

    # A listener might disappear before health answers. Reject even brief exposure,
    # a replaced directory, a lost watch or a queue overflow (wd = -1).
    def unused():
        require(snapshot() == before and watch() == initial, "Activity or lost watch")
        data = events.read(1 << 24) or b""
        require(len(data) < (1 << 24) - 272 and b"daemon.sock\0" not in data and b"\xff"*4 not in data, "Possible use")

    try:
        activate(new, target)
    except Exception as error:
        unused()
        run(old / binary, "daemon", "stop")
        with db.with_name("daemon.lock").open("a") as guard:
            fcntl.flock(guard, exclusive)
            unused()
            with closing(sql.connect(cold.as_uri() + "?mode=ro", uri=True)) as saved:
                saved.backup(sql.connect(db))
        activate(old, start)
        return error

def watch():
    return libc.inotify_add_watch(events.fileno(), os.fsencode(db.parent), 0x180)  # CREATE | MOVED_TO

reports = {}
try:
    usage = "Usage: ./install.py v1.2.3 COMMIT DB(yes/no/unknown) REHEARSAL(passed/not-needed) quiet"
    require(len(sys.argv) == 6 and sys.stdin.isatty(), usage)
    require(sys.platform == "linux" and os.uname().machine == "x86_64", "Requires Linux amd64")
    _, tag, commit, schema, trial, quiet = sys.argv
    require(re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", tag) and re.fullmatch("[0-9a-f]{40}", commit), usage)
    require(quiet == "quiet" and (trial == "passed" or (schema, trial) == ("no", "not-needed")), usage)
    require(schema in ("yes", "no", "unknown"), usage)
    base.mkdir(parents=True, exist_ok=True)
    lock = (base / "install.lock").open("a")
    fcntl.flock(lock, exclusive)
    require(not pending.exists(), f"Keep paused. Check {pending} for recovery")
    herdr = os.environ["HERDR_BIN_PATH"]
    state = Path(os.path.normpath(os.environ["HERDR_PLUGIN_STATE_DIR"]))
    config = Path(os.environ["HERDR_PLUGIN_CONFIG_DIR"])
    require(state.is_absolute() and config.is_absolute(), "Specify absolute plugin paths")
    require(os.path.isabs(os.environ["HERDR_SOCKET_PATH"]), "Expected an absolute herdr socket")
    suffix = hashlib.sha256(os.fsencode(os.path.normpath(os.environ["HERDR_SOCKET_PATH"]))).hexdigest()[:12]
    db = state / ("srv-" + suffix) / "state.db"
    for other in set(state.glob("srv-*/daemon.lock")) - {db.with_name("daemon.lock")}:
        with other.open() as check:
            fcntl.flock(check, exclusive)
    old, start = linked()
    require(start.items() <= health(old).items(), "Unexpected running build")

    release = read("gh", "release", "view", tag, "--repo", repo, "--json", "isDraft,body")
    require(release["isDraft"] is False, "Publish the release first")
    notes = next(line for line in release["body"].splitlines() if line.strip() and not line.startswith("#"))
    with tempfile.TemporaryDirectory() as box:
        run("gh", "release", "download", tag, "--repo", repo, "--dir", box, "-p", asset, "-p", "SHA256SUMS")
        archive = Path(box) / asset
        run("gh", "release", "verify", tag, "--repo", repo)
        run("gh", "release", "verify-asset", tag, archive, "--repo", repo)
        run("gh", "attestation", "verify", archive, "--repo", repo, "--signer-workflow",
            repo + "/.github/workflows/release.yml", "--source-ref", "refs/tags/" + tag, "--source-digest", commit)
        checksum = hashlib.sha256(archive.read_bytes()).hexdigest()
        require((Path(box) / "SHA256SUMS").read_text().split() == [checksum, asset], "Checksum mismatch")
        new = Path(tempfile.mkdtemp(prefix=tag + "-", dir=base))
        with tarfile.open(archive) as package:
            package.extractall(new, filter="data")
    target = dict(version=tag[1:], commit=commit)
    require(read(new / binary, "version", "--json") == target, "Unexpected release")
    backup = Path(tempfile.mkdtemp(prefix="backup-", dir=base))
    before = snapshot(backup / "online.db")
    shutil.copytree(config, backup / "config")
    programs = [Path(shutil.which(p)) for p in ("herdr-agentisan", "devctl")]
    for path in programs:
        require(path.parent.resolve() != (old / "bin").resolve(), "PATH points into the active plugin")
        require(os.access(new / "bin" / path.name, os.X_OK), "Incomplete release")
        shutil.copy2(path, backup)

    print(f"1. {start['commit'][:7]} -> {tag} ({commit[:7]}) {notes} https://github.com/{repo}/releases/tag/{tag}")
    print(f"2. Database changes: {schema}\n3. Backup: {backup}")
    print(f"4. Worker rehearsal: {trial}")
    print("5. Worker reports teams quiet. Stay paused through comparison.")
    termios.tcflush(0, termios.TCIFLUSH)
    require(input("Type yes to install: ") == "yes", "Cancelled")
    for sig in (signal.SIGINT, signal.SIGHUP, signal.SIGTERM, signal.SIGQUIT):
        signal.signal(sig, lambda *_: None)
    libc = ctypes.CDLL(None)
    events = os.fdopen(libc.inotify_init1(os.O_NONBLOCK), "rb", buffering=0)
    initial = watch()
    require(initial >= 0, "Cannot monitor daemon socket")
    note = backup / "recovery"
    message = f"Keep paused. Owner decision needed. Backup {backup}. Old {old}, new {new}."
    note.write_text(message)
    # A full disk can prevent even a short write after the stop. Prepare both outcomes now.
    for root, info in ((old, start), (new, target)):
        for on in (False, True, None):
            reports[root, on] = backup / f"status-{len(reports)}"
            reports[root, on].write_text(f"{message}\n{status(info, on, root == new)}\n")
    note.replace(pending)
    failure = switch()
    if not failure:
        for dest in [base / "current", *programs]:
            with tempfile.TemporaryDirectory(dir=dest.parent) as stage:
                link = Path(stage) / dest.name
                link.symlink_to(new if dest.name == "current" else new / "bin" / dest.name)
                link.replace(dest)
    pending.unlink()
    if failure:
        sys.exit(f"Install failed ({failure}). The old version is back and checked.\n{status(start, True)}")
    print(f"Installed {tag}. Keep paused for the worker check.")
except Exception as error:
    result = "Message service and linked version unknown. Check the server and plugin."
    try:
        root, info = linked()
        uncertain = getattr(error, "cmd", ())[-2:] == ("daemon", "stop") or (not reports and pending.exists())
        on = bool(health(root)) and (None if uncertain else True)
        result = status(info, on, (root, on) in reports and root == new)
        if pending.exists() and (root, on) in reports:
            reports[root, on].replace(pending)
    except Exception as probe:
        error = f"{error}. Recovery check failed: {probe}"
    hint = f" Owner decision needed. See {pending}" if pending.exists() else ""
    sys.exit(f"{error}.{hint}\n{result}")
