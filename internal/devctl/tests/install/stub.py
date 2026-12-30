#!/usr/bin/python3 -I
"""One private host's gh, herdr and two generations of the plugin CLI."""
import hashlib
import json
import os
import shutil
import signal
import socket
import sqlite3
import sys
from pathlib import Path

home = Path.home()
assert Path.cwd() == home and Path(os.environ["HERDR_SOCKET_PATH"]) == home / "h.sock"
case = (home / "case").read_text()
exe = Path(sys.argv[0])
args = sys.argv[1:]
registry = home / "registry"
running = home / "running"
db, = (home / "state").glob("srv-*/state.db")
repo = "abanna/herdr-agentisan"
tag = "v1.2.3"
asset = "herdr-agentisan_linux_amd64.tar.gz"


def log(event):
    with (home / "log").open("a") as out:
        print(event, file=out)


def expose():
    os.chdir(db.parent)
    with socket.socket(socket.AF_UNIX) as listener:
        listener.bind("daemon.sock")
        listener.listen()
    # Leave no socket by its watched name, even for a start that served a read.
    Path("daemon.sock").rename("was-listening")


def update(sql):
    with sqlite3.connect(db) as con:
        con.execute(sql)


if exe.name == "gh":
    assert args[args.index("--repo") + 1] == repo
    if args[:1] == ["release"]:
        assert args[2] == tag
    if args[:2] == ["release", "view"]:
        if case == "offline":
            sys.exit(1)
        print(json.dumps({"isDraft": case == "draft", "body": "# Changes\n\nBetter reports\nAnother change"}))
    elif args[:2] == ["release", "download"]:
        if case == "download":
            sys.exit(1)
        dest = Path(args[args.index("--dir") + 1])
        assert dest.is_relative_to(home)
        assert asset in args and "SHA256SUMS" in args
        archive = shutil.copyfile(home / asset, dest / asset)
        if case == "archive":
            archive.write_bytes(b"invalid")
        sha = hashlib.sha256(archive.read_bytes()).hexdigest()
        (dest / "SHA256SUMS").write_text(("0" * 64 if case == "checksum" else sha) + "  " + asset + "\n")
    else:
        if args[:2] == ["release", "verify"]:
            proof = "release-proof"
        elif args[:2] == ["release", "verify-asset"]:
            assert Path(args[3]).read_bytes() == (home / asset).read_bytes()
            proof = "asset-proof"
        else:
            assert args[:2] == ["attestation", "verify"]
            assert Path(args[2]).read_bytes() == (home / asset).read_bytes()
            assert args[args.index("--source-ref") + 1] == "refs/tags/" + tag
            assert args[args.index("--source-digest") + 1] == "b" * 40
            assert args[args.index("--signer-workflow") + 1] == repo + "/.github/workflows/release.yml"
            proof = "build-proof"
        log(proof)
        if case == proof:
            sys.exit(1)
elif exe.name == "herdr":
    assert args[0] == "plugin"
    if args[1] == "list":
        plugin = dict(plugin_id="nerdsrun.agentisan", plugin_root=registry.read_text(), enabled=True)
        print(json.dumps({"result": {"plugins": [plugin]}}))
    elif args[1] == "link":
        root = Path(args[2])
        assert root.is_relative_to(home)
        registry.write_text(str(root))
        if case == "link" and root.name != "old folder":
            sys.exit(1)
    else:
        assert args[1:] == ["action", "invoke", "daemon-restart", "--plugin", "nerdsrun.agentisan"]
        build = (Path(registry.read_text()) / "herdr-plugin.toml").read_text()
        log("start " + build)
        if build == "a":
            if case in ("old-fails", "arrival-old-fails"):
                sys.exit(1)
        else:
            update("pragma user_version=15")
            if case == "stop-late-second":
                running.write_text("b")
                sys.exit("start did not confirm readiness")
            if case == "column":
                update("alter table workers add column extra text")
            if case in ("used", "row-board_marks"):
                update("update board_marks set seq=1")
            if case.startswith("row-") and case != "row-board_marks":
                update("update " + case[4:] + " set value='changed'")
            if case == "deleted":
                update("delete from messages")
            if case == "query":
                update("alter table messages rename to unreadable")
            if case == "lost-watch":
                # Same files, new directory inode. A watch on the old one is no longer proof.
                prior = db.parent.rename(home / "moved")
                shutil.copytree(prior, db.parent)
            if case in ("start", "column", "full-restore", "locked", "late-use", "late-socket", "stop-again", "old-fails",
                        "used", "deleted", "lost-watch", "query") or case.startswith("row-"):
                sys.exit(1)
            expose()
            if case == "exposed":
                sys.exit(1)
        running.write_text(build)
else:
    assert exe.name == "herdr-agentisan"
    build = (exe.parent.parent / "herdr-plugin.toml").read_text()
    version = "1.2.3" if build == "b" else "0.1.0"
    if args == ["version", "--json"]:
        print(json.dumps(dict(version=version, commit=("c" if case == "stamp" and build == "b" else build) * 40)))
    elif args == ["daemon", "health", "--json"]:
        now = running.read_text()
        if now == "-":
            # A read-only observer, even when the installer can no longer write a file.
            if case != "full-restore":
                log("health off")
            sys.exit("no daemon answering")
        assert now == build
        log("health " + now)
        if now == "b":
            if case == "warming" and not (home / "warming").exists():
                (home / "warming").touch()
                sys.exit(1)
            if case == "broken-health":
                sys.exit("invalid response")
            if case == "wrong-version":
                version = "99.0.0"
        wrong = (case == "stale" and now == "a") or (case == "wrong-commit" and now == "b")
        print(json.dumps(dict(version=version, commit=("c" if wrong else now) * 40, pid=1234)))
    else:
        assert args == ["daemon", "stop"]
        log("stop")
        if case in ("stop-late", "stop-late-rerun") or (case == "stop-late-second" and running.read_text() == "b"):
            # The test owns the daemon lock until it lets this service finish.
            sys.exit("timed out waiting for the daemon to stop")
        if running.read_text() == "a":
            if case == "stop-timeout":
                running.write_text("-")
                sys.exit("timed out waiting for the daemon to stop")
            if case == "stop-error":
                sys.exit(1)
            if case in ("interrupt", "quit", "hangup", "terminate"):
                sig = dict(interrupt=signal.SIGINT, quit=signal.SIGQUIT, hangup=signal.SIGHUP, terminate=signal.SIGTERM)
                os.kill(os.getppid(), sig[case])
            if case == "cold":
                backup, = (home / ".local/share/herdr-agentisan").glob("backup-*")
                (backup / "cold.db").mkdir()
            if case in ("arrival", "arrival-old-fails"):
                update("insert into messages values(2,'arrived')")
        else:
            if case == "late-use":
                update("insert into messages values(2,'late')")
            if case == "late-socket":
                expose()
            if case == "stop-again":
                sys.exit(1)
        running.write_text("-")
