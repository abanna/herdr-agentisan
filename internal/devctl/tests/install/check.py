"""Exercise the executable over a pseudo-terminal with no inherited live endpoints."""
import fcntl
import hashlib
import os
import pty
import resource
import select
import shutil
import sqlite3
import subprocess
import sys
import tarfile
from pathlib import Path

home = Path(sys.argv[1])
case = sys.argv[2]
paths = {"HOME": home, "HERDR_SOCKET_PATH": home / "h.sock", "HERDR_PLUGIN_STATE_DIR": home / "state",
         "HERDR_PLUGIN_CONFIG_DIR": home / "config"}
assert not list(home.iterdir()) and all(Path(os.environ[k]).resolve() == p for k, p in paths.items())
script = Path("../../install.py").resolve(strict=True)
base = home / ".local/share/herdr-agentisan"
base.mkdir(parents=True)
marker = base / "needs-attention"
if case in ("empty-marker", "damaged-marker"):
    marker.write_bytes(b"" if case == "empty-marker" else b"\xff")
if case == "marker":
    marker.mkdir()
if case == "publish":
    (base / "current").mkdir()
config = home / "config"
if case != "missing-config":
    config.mkdir()
    (config / "settings").write_text("paused")
server = hashlib.sha256(os.fsencode(home / "h.sock")).hexdigest()[:12]
db = home / "state" / ("srv-" + server) / "state.db"
db.parent.mkdir(parents=True)
if case in ("locked", "second-server", "concurrent"):
    path = {"locked": db.with_name("daemon.lock"), "second-server": home / "state/srv-other/daemon.lock",
            "concurrent": base / "install.lock"}[case]
    path.parent.mkdir(exist_ok=True)
    held = path.open("w")
    fcntl.flock(held, fcntl.LOCK_EX)

con = sqlite3.connect(db)
con.execute("pragma journal_mode=wal")
con.execute("pragma user_version=14")
for table in "workers messages handoffs board_posts send_origins".split():
    if case == "missing-table" and table == "send_origins":
        continue
    con.execute(f"create table {table}(id integer primary key, value text)")
    con.execute(f"insert into {table} values(1,'original')")
con.execute("create table board_marks(project text, seq integer)")
con.execute("insert into board_marks values('one',0)")
if case == "integrity":
    con.execute("create index damaged on messages(value)")
    con.execute("pragma writable_schema=on")
    con.execute("update sqlite_master set sql=replace(sql,'(value)','(id)') where name='damaged'")
con.commit()
if case == "integrity":
    con.close()

bin_dir = home / "bin"
bin_dir.mkdir()
(home / "case").write_text(case)
old = home / "old folder"
(home / "registry").write_text(str(old))
(home / "running").write_text("a")
for root, build in [(old, "a"), (home / "release", "b")]:
    (root / "bin").mkdir(parents=True)
    (root / "herdr-plugin.toml").write_text(build)
    for program in ("herdr-agentisan", "devctl"):
        if case == "missing-release-tool" and build == "b" and program == "devctl":
            continue
        target = root / "bin" / program
        shutil.copyfile("tests/install/stub.py", target)
        target.chmod(0o700)
        if build == "a" and not (case == "missing-program" and program == "devctl"):
            shutil.copy(target, bin_dir / program)
for program in ("gh", "herdr"):
    shutil.copy(bin_dir / "herdr-agentisan", bin_dir / program)
if case == "stale-link":
    (bin_dir / "devctl.new").symlink_to("absent")
archive = home / "herdr-agentisan_linux_amd64.tar.gz"
with tarfile.open(archive, "w:gz") as tar:
    tar.add(home / "release", arcname=".")
env = dict(os.environ, PATH=str(bin_dir), HERDR_BIN_PATH=str(bin_dir / "herdr"))
assert all(shutil.which(p, path=env["PATH"]) == str(bin_dir / p) for p in ("gh", "herdr", "herdr-agentisan"))
if case == "old-path":
    env["PATH"] = str(old / "bin") + ":" + str(bin_dir)
if case == "wrong-socket":
    env["HERDR_SOCKET_PATH"] = "relative"
if case in ("wrong-commit", "wrong-version", "broken-health"):
    # Exercise exhaustion without adding forty seconds to every Go suite.
    original = script.read_text()
    assert original.count("range(40)") == 1
    script = home / "short.py"
    script.write_text(original.replace("range(40)", "range(2)"))
    script.chmod(0o700)
if case == "full-restore":
    # Enforce the reviewer's write limit through the error handler, not just the SQLite copy.
    original = script.read_text()
    restore = "                saved.backup(sql.connect(db))"
    assert original.count(restore) == 1
    script = home / "limited.py"
    script.write_text(original.replace(restore, """                import resource
                resource.setrlimit(resource.RLIMIT_FSIZE, (0, resource.RLIM_INFINITY))
""" + restore))
    script.chmod(0o700)
if case == "watch-error":
    original = script.read_text()
    assert original.count("libc.inotify_add_watch(") == 1
    script = home / "watch.py"
    script.write_text(original.replace("libc.inotify_add_watch(", "(lambda *args: -1)("))
    script.chmod(0o700)

if case.startswith("stop-late"):
    stopping = db.with_name("daemon.lock").open("a")
    fcntl.flock(stopping, fcntl.LOCK_EX)
master, slave = pty.openpty()
if case == "early-yes":
    os.write(master, b"yes\n")
args = [script, "v1.2.3", "b" * 40, "yes", "passed", "quiet"]
if case == "failed-trial":
    args[4] = "failed"
if case == "unknown":
    args[3] = "unknown"
if case == "no-trial":
    args[3:5] = ["no", "not-needed"]
if case == "usage":
    args[1] = "v1.2.3-rc1"
if case == "commit":
    args[2] = "--help"
if case == "not-quiet":
    args[5] = "busy"
stdin = subprocess.DEVNULL if case == "no-terminal" else slave
with subprocess.Popen(args, env=env, cwd=home, stdin=stdin, stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as proc:
    output = b""
    while b"Type yes to install" not in output:
        if not select.select([proc.stdout], [], [], 30)[0]:
            proc.kill()
            raise TimeoutError(output)
        chunk = os.read(proc.stdout.fileno(), 4096)
        if not chunk:
            break
        output += chunk
    if case == "full-before":
        resource.prlimit(proc.pid, resource.RLIMIT_FSIZE, (0, 0))
    os.write(master, b"Yes\n" if case in ("cancel", "early-yes") else b"yes\n")
    output += proc.communicate(timeout=75)[0]
text = output.decode()
log = (home / "log").read_text().splitlines() if (home / "log").exists() else []
print(proc.returncode, text, log)
linked = Path((home / "registry").read_text())
running = (home / "running").read_text()
assert "Traceback" not in text
if case in ("usage", "commit", "not-quiet", "no-terminal", "empty-marker", "damaged-marker", "marker",
            "second-server", "concurrent", "missing-config", "missing-program", "offline", "draft", "download",
            "release-proof", "asset-proof", "build-proof", "checksum", "archive", "stamp", "stale", "integrity",
            "missing-release-tool", "old-path", "wrong-socket", "failed-trial", "missing-table", "watch-error"):
    assert proc.returncode and "stop" not in log and linked == old and running == "a"
    if case.startswith(("empty-", "damaged-")) or case == "marker":
        assert str(marker) in text and "recovery" in text.lower()
    if case.endswith("-proof"):
        assert case in log
    if case != "watch-error":
        assert "Type yes" not in text
    sys.exit(0)

assert log[:4] == ["health a", "release-proof", "asset-proof", "build-proof"]
backup, = base.glob("backup-*")
lines = text.split("Type yes to install")[0].splitlines()
assert len(lines) == 5 and "v1.2.3" in lines[0] and "Better reports" in lines[0]
assert "database" in lines[1].lower() and args[3] in lines[1] and str(backup) in lines[2]
assert "rehearsal" in lines[3].lower() and args[4] in lines[3] and "quiet" in lines[4].lower()
assert (backup / "config/settings").read_text() == "paused"
for name in ("herdr-agentisan", "devctl"):
    assert (backup / name).read_bytes() == (old / "bin" / name).read_bytes()
assert sqlite3.connect(backup / "online.db").execute("select value from messages").fetchall() == [("original",)]
if case in ("cancel", "early-yes", "full-before"):
    assert proc.returncode and "stop" not in log and linked == old and running == "a" and not marker.exists()
    sys.exit(0)

assert "stop" in log
con.close()
current = sqlite3.connect(db)
schema = current.execute("pragma user_version").fetchone()[0]
if case in ("cold", "arrival", "link", "start", "column"):
    assert proc.returncode and not marker.exists() and running == "a" and linked == old
    assert log[-2:] == ["start a", "health a"] and schema == 14 and "old version" in text.lower()
    assert not (bin_dir / "devctl").is_symlink() and not (base / "current").exists()
    if case in ("cold", "arrival"):
        assert "start b" not in log
    if case == "arrival":
        assert current.execute("select value from messages where id=2").fetchone() == ("arrived",)
    if case in ("start", "column"):
        assert "start b" in log and log.count("stop") == 2
        assert len(current.execute("pragma table_info(workers)").fetchall()) == 2
    sys.exit(0)

if case in ("install", "warming", "interrupt", "hangup", "terminate", "quit", "no-trial", "unknown", "stale-link"):
    assert not proc.returncode and "Installed" in text and "paused" in text.lower()
    assert schema == 15 and running == "b" and (base / "current").resolve() == linked != old
    assert not marker.exists() and log[-1] == "health b" and "start a" not in log
    for name in ("herdr-agentisan", "devctl"):
        assert (bin_dir / name).resolve() == linked / "bin" / name
    if case == "warming":
        assert log.count("health b") > 1
    sys.exit(0)

assert proc.returncode and marker.is_file() and "decision" in text.lower() and str(backup) in marker.read_text()
command = "herdr plugin action invoke daemon-restart --plugin nerdsrun.agentisan"
uncertain = "Message service: still answering. Stop may be in progress. Recheck."
warning = "This retries the new version from the failed install."
if case.startswith("stop-late"):
    second = case == "stop-late-second"
    assert log.count("stop") == (2 if second else 1)
    assert running == ("b" if second else "a") and log[-1] == "health " + running
    assert (linked == old) == (not second) and schema == (15 if second else 14)
    reports = [text, marker.read_text()]
    if case == "stop-late-rerun":
        retry = subprocess.run(args, env=env, cwd=home, stdin=slave, capture_output=True, text=True, timeout=15)
        assert retry.returncode and marker.read_text() == reports[1]
        assert (home / "log").read_text().splitlines() == log + ["health a"]
        reports.extend([retry.stderr, marker.read_text()])
    # End the service only after the last probe, without a timing race.
    (home / "running").write_text("-")
    stopping.close()
    for report in reports:
        status, restart = report.strip().splitlines()[-2:]
        assert "Message service: on" not in report and status.startswith(uncertain), report
        assert ("1.2.3" if second else "0.1.0") in status and restart == command
        assert (warning in status) == second
    sys.exit(0)
if case in ("old-fails", "arrival-old-fails"):
    assert "start a" in log and schema == 14
    if case == "arrival-old-fails":
        assert current.execute("select value from messages where id=2").fetchone() == ("arrived",)
elif case in ("stop-error", "stop-timeout"):
    assert "start b" not in log
else:
    assert "start b" in log and "start a" not in log and schema == 15
    assert sqlite3.connect(backup / "cold.db").execute("pragma user_version").fetchone() == (14,)
    if case == "used":
        assert current.execute("select seq from board_marks").fetchone() == (1,)
    if case == "late-use":
        assert current.execute("select value from messages where id=2").fetchone() == ("late",)
    if case in ("exposed", "used", "wrong-commit", "wrong-version", "broken-health") or case.startswith("row-"):
        assert log.count("stop") == 1
    if case in ("late-socket", "late-use", "stop-again", "locked"):
        assert log.count("stop") == 2

# The PATH copies still point to the old client in all six cases. Only the
# plugin registry identifies which binary the recovery action will launch.
if case in ("stop-timeout", "old-fails", "arrival-old-fails", "stop-again", "late-use", "full-restore"):
    assert running == "-" and current.execute("pragma integrity_check").fetchone() == ("ok",)
    assert (linked == old) == (schema == 14)
    version = "0.1.0" if linked == old else "1.2.3"
    for report in (text, marker.read_text()):
        lines = report.strip().splitlines()
        assert lines[-1] == command, report
        assert (warning in lines[-2]) == (linked != old), report
        assert "Message service: off" in lines[-2] and version in lines[-2], report
    if case != "full-restore":
        assert "health off" in log
if case in ("publish", "stop-error"):
    assert running in ("a", "b")
    for report in (text, marker.read_text()):
        lines = report.strip().splitlines()
        assert warning not in report
        if case == "stop-error":
            assert lines[-2].startswith(uncertain) and "0.1.0" in lines[-2] and lines[-1] == command
        else:
            assert "Message service: on" in lines[-1] and "1.2.3" in lines[-1]
