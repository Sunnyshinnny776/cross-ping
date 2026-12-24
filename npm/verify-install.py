#!/usr/bin/env python3
"""Exercise actual npm packages using a disposable read-only loopback registry."""

import argparse
import base64
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import shlex
import shutil
import signal
import subprocess
import tarfile
import tempfile
from threading import Thread
from urllib.parse import urlsplit


def check(ok, message):
    if not ok:
        raise RuntimeError(message)


def run(args, env, cwd, *, data=None, code=0):
    p = subprocess.run(args, cwd=cwd, env=env, input=data, text=True, capture_output=True, timeout=60)
    check(p.returncode == code, f"{args[0]} {args[1:]}: exit {p.returncode}\n{p.stderr}\n{p.stdout}")
    return p.stdout, p.stderr


def registry(packages):
    blobs = {}
    metadata = {}
    for archive in packages.glob("*.tgz"):
        with tarfile.open(archive) as tar:
            pkg = json.load(tar.extractfile("package/package.json"))
        name = pkg["name"]
        check(name not in metadata, f"duplicate tarball for {name}")
        metadata[name] = pkg
        blobs[archive.name] = archive.read_bytes()
    main = metadata["cross-ping"]
    check(set(metadata) == {"cross-ping", *main["optionalDependencies"]}, "incomplete package set")

    class Reader(BaseHTTPRequestHandler):
        def do_GET(self):
            key = urlsplit(self.path).path.lstrip("/")
            if key in metadata:
                pkg = metadata[key]
                payload = json.dumps(
                    {
                        "name": key,
                        "dist-tags": {"latest": pkg["version"]},
                        "versions": {pkg["version"]: pkg},
                    }
                ).encode()
                mime = "application/json"
            elif key.startswith("tarballs/") and key[9:] in blobs:
                payload = blobs[key[9:]]
                mime = "application/octet-stream"
            else:
                self.send_error(404)
                return
            self.send_response(200)
            self.send_header("Content-Type", mime)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def log_message(self, *args):
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Reader)
    url = f"http://127.0.0.1:{server.server_port}/"
    for name, pkg in metadata.items():
        version = pkg["version"]
        check(version == main["version"], f"mixed version for {name}")
        filename = f"{name}-{version}.tgz"
        integrity = base64.b64encode(hashlib.sha512(blobs[filename]).digest()).decode()
        pkg["dist"] = {"tarball": url + "tarballs/" + filename, "integrity": "sha512-" + integrity}
    return server, url, main


def host_round_trip(prefix, native, env, root):
    # The process is the configured agy ancestor for this isolated fixture.
    # Neither a real provider nor Node is used to invoke the registered commands.
    empty_path = root / "no launchers"
    empty_path.mkdir()
    if os.uname().sysname == "Linux":
        # proc.Arguments uses argv[0], which may name a symlink to /proc/self/exe.
        host = os.fsdecode(Path("/proc/self/cmdline").read_bytes().split(b"\0", 1)[0])
    else:
        host = subprocess.check_output(
            ["/bin/ps", "-p", str(os.getpid()), "-o", "comm="], text=True
        ).strip()
    env = {**env, "PATH": str(empty_path), "CROSS_PING_AGY_BIN": host}
    agy = Path(env["HOME"]) / ".gemini"
    rows = json.loads((agy / "config/hooks.json").read_text())["cross-ping"]
    hook = shlex.split(rows["SessionStart"][0]["command"])
    mcp = json.loads((agy / "config/mcp_config.json").read_text())["mcpServers"]["cross-ping"]
    check(
        Path(hook[0]) == native and Path(mcp["command"]) == native,
        "registered path is not the packaged binary",
    )
    for sid in ("sender", "reader"):
        payload = json.dumps({"conversationId": sid, "workspacePaths": [str(root)]})
        out, _ = run(
            ["/bin/sh", "-c", rows["SessionStart"][0]["command"]],
            {**env, "CROSS_PING_NAME": sid},
            root,
            data=payload,
        )
        check(
            sid in json.loads(out)["injectSteps"][0]["systemMessage"]["systemMessage"],
            "registration failed",
        )
    launcher = prefix / "bin/crossping"
    # Only the terminal launcher needs Node.
    text, _ = run(
        [launcher, "send", "--from", "sender", "--summary", "Package check", "reader", "UTF-8 收件"],
        {**env, "PATH": str(Path(shutil.which("node")).parent) + os.pathsep + env["PATH"]},
        root,
    )
    mid = text.split("Message id: ")[-1].strip()
    state = Path(env["CROSS_PING_STATE_DIR"])
    receipt = state / "sent" / (mid + ".json")
    check(json.loads(receipt.read_text())["status"] == "pending", "not queued")
    req = {
        "jsonrpc": "2.0",
        "id": 1,
        "method": "tools/call",
        "params": {"name": "check_inbox", "arguments": {"session_id": "reader"}},
    }
    command = [mcp["command"], *mcp["args"]]

    def pickup():
        out, _ = run(command, {**env, **mcp.get("env", {})}, root, data=json.dumps(req) + "\n")
        result = json.loads(out)["result"]
        check(not result.get("isError"), result)
        return result["content"][0]["text"]

    got = pickup()
    check(mid in got and "Package check" in got and got.endswith("UTF-8 收件"), "wrong envelope")
    check(pickup() == "No new messages in the inbox.", "duplicate pickup")
    r = json.loads(receipt.read_text())
    check(r["status"] == "delivered" and r["transport"]["kind"] == "check-inbox", "not confirmed")


def verify_interrupt(launcher, env, root):
    # The ping proves the native child is listening before its parent receives SIGINT.
    import selectors

    with subprocess.Popen(
        [launcher, "mcp"],
        env=env,
        cwd=root,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        text=True,
        start_new_session=True,
    ) as child:
        try:
            child.stdin.write('{"jsonrpc":"2.0","id":17,"method":"ping"}\n')
            child.stdin.flush()
            with selectors.DefaultSelector() as poll:
                poll.register(child.stdout, selectors.EVENT_READ)
                check(poll.select(timeout=10), "native MCP did not become ready")
            check(json.loads(child.stdout.readline())["id"] == 17, "MCP ping failed")
            child.send_signal(signal.SIGINT)
            check(child.wait(timeout=5) == -signal.SIGINT, "launcher did not preserve SIGINT")
        finally:
            if child.poll() is None:
                os.killpg(child.pid, signal.SIGKILL)


def check_publish_report(report, name, filename):
    # npm versions print either the package record or a map keyed by its name.
    entry = report.get(name, report)
    check(
        entry.get("name") == name and entry.get("filename") == filename, f"dry-run mismatch: {filename}"
    )


def verify(packages):
    npm = shutil.which("npm")
    node = shutil.which("node")
    check(npm and node, "npm and node are required")
    with tempfile.TemporaryDirectory(prefix="cross-ping npm ") as work:
        root = Path(work).resolve()
        home = root / "home"
        home.mkdir()
        env = {
            "PATH": os.environ["PATH"],
            "HOME": str(home),
            "USERPROFILE": str(home),
            "CROSS_PING_HOME": str(root / "cross-ping"),
            "CROSS_PING_STATE_DIR": str(root / "state"),
            "CLAUDE_CONFIG_DIR": str(root / "absent-claude"),
            "CODEX_HOME": str(root / "absent-codex"),
            "npm_config_cache": str(root / "cache"),
            "npm_config_userconfig": str(root / "npmrc"),
            "npm_config_globalconfig": str(root / "globalrc"),
            "npm_config_audit": "false",
            "npm_config_fund": "false",
            "npm_config_update_notifier": "false",
            "npm_config_ignore_scripts": "true",
        }
        for key in ("SystemRoot", "COMSPEC", "PATHEXT", "TEMP", "TMP", "TMPDIR"):
            if key in os.environ:
                env[key] = os.environ[key]
        platform, cpu = (
            subprocess.check_output([node, "-p", "process.platform+' '+process.arch"], text=True)
            .strip()
            .split()
        )
        server, url, main = registry(packages)
        env["npm_config_registry"] = url
        archive = packages / f"cross-ping-{main['version']}.tgz"

        def install(prefix, *options):
            run(
                [npm, "install", "--global", "--prefix", prefix, "--ignore-scripts", *options, archive],
                env,
                root,
            )

        thread = Thread(target=server.serve_forever)
        thread.start()
        try:
            install(root / "cache seed", "--include=optional")
        finally:
            server.shutdown()
            server.server_close()
            thread.join()
        env["npm_config_offline"] = "true"

        # npm requires an explicit distribution tag even for a prerelease dry run.
        tag = ["--tag", "next"] if "-" in main["version"].split("+", 1)[0] else []
        for name in [*main["optionalDependencies"], main["name"]]:
            tgz = packages / f"{name}-{main['version']}.tgz"
            out, _ = run([npm, "publish", "--dry-run", *tag, "--ignore-scripts", "--json", tgz], env, root)
            check_publish_report(json.loads(out), name, tgz.name)
        prefix = root / "offline prefix"
        install(prefix, "--include=optional")

        def alias(prefix, name):
            return prefix / (name + ".cmd") if platform == "win32" else prefix / "bin" / name

        def modules(prefix):
            return prefix / "node_modules" if platform == "win32" else prefix / "lib/node_modules"

        native_name = f"cross-ping-{'windows' if platform == 'win32' else platform}-{cpu}"
        native_file = "cross-ping.exe" if platform == "win32" else "cross-ping"
        (native,) = modules(prefix).glob("**/" + native_name + "/bin/" + native_file)
        for package in (modules(prefix) / "cross-ping", native.parent.parent):
            for notice in ("LICENSE", "THIRD_PARTY_NOTICES.txt"):
                check((package / notice).stat().st_size > 0, f"missing {notice}: {package.name}")
        for name in ("cross-ping", "crossping"):
            launcher = alias(prefix, name)
            out, _ = run([launcher, "version"], env, root)
            check(out.strip() == main["version"], f"wrong version: {name}")
            out, _ = run([launcher, "--help"], env, root)
            check("Usage:" in out, "missing help")
            _, err = run([launcher, "unknown-command"], env, root, code=2)
            check("Unknown command" in err, "missing native diagnostic")
        check(not Path(env["CROSS_PING_HOME"]).exists(), "installation created runtime state")
        pong, _ = run(
            [alias(prefix, "cross-ping"), "mcp"],
            env,
            root,
            data='{"jsonrpc":"2.0","id":1,"method":"ping"}\n',
        )

        check(json.loads(pong) == {"jsonrpc": "2.0", "id": 1, "result": {}}, "MCP stdio ping failed")
        if platform != "win32":
            verify_interrupt(alias(prefix, "crossping"), env, root)
        installed = modules(prefix) / "cross-ping/bin/cross-ping.cjs"
        _, err = run(
            [
                node,
                "-e",
                "Object.defineProperty(process, 'arch', {value:'unknown'}); require(process.argv[1]);",
                installed,
            ],
            env,
            root,
            code=1,
        )
        check(
            "Unsupported platform: " + platform + "/unknown." in err, "unsupported platform diagnostic"
        )
        diagnostic = "Reinstall cross-ping with optional dependencies for " + platform + "/" + cpu + "."
        original = native.read_bytes()
        native.write_bytes(b"damaged package payload")
        _, err = run([alias(prefix, "crossping"), "version"], env, root, code=1)
        check(diagnostic in err, "damaged package diagnostic")
        native.write_bytes(original)

        if platform in ("darwin", "linux"):
            agy = home / ".gemini"
            fixtures = {
                "config/hooks.json": {"other": {"Stop": []}},
                "config/mcp_config.json": {"mcpServers": {"other": {"command": "existing"}}},
                "antigravity-cli/settings.json": {"userSetting": True},
            }
            before = {}
            for name, value in fixtures.items():
                p = agy / name
                p.parent.mkdir(parents=True, exist_ok=True)
                before[p] = (json.dumps(value, indent=2) + "\n").encode()
                p.write_bytes(before[p])
            run([alias(prefix, "crossping"), "enable", "--wake=off"], env, root)
            host_round_trip(prefix, native, env, root)
            moved = root / "relocated prefix"
            prefix.rename(moved)
            out, _ = run([alias(moved, "crossping"), "status"], env, root)
            check(
                "Rerun cross-ping enable" in out and str(native) in out, "missing stale-path diagnostic"
            )
            native = moved / native.relative_to(prefix)
            prefix = moved
            run([alias(prefix, "crossping"), "enable", "--wake=off"], env, root)
            registration = json.loads((agy / "config/mcp_config.json").read_text())["mcpServers"][
                "cross-ping"
            ]
            check(Path(registration["command"]) == native, "relocation repair failed")
            run([alias(prefix, "crossping"), "disable"], env, root)
        run(
            [npm, "uninstall", "--global", "--prefix", prefix, "--ignore-scripts", "cross-ping"],
            env,
            root,
        )
        check(
            not alias(prefix, "crossping").exists()
            and not alias(prefix, "cross-ping").exists()
            and not native.exists(),
            "uninstall left package files",
        )
        if platform in ("darwin", "linux"):
            check(
                all(p.read_bytes() == raw for p, raw in before.items()),
                "provider fixtures not restored",
            )
        project = root / "omitted"
        project.mkdir()
        (project / "package.json").write_text('{"private":true}')
        run(
            [npm, "install", "--prefix", project, "--omit=optional", "--ignore-scripts", archive],
            env,
            project,
        )
        check(
            not list((project / "node_modules").rglob(native_name)),
            "optional platform package was installed",
        )
        _, err = run(
            [node, project / "node_modules/cross-ping/bin/cross-ping.cjs", "version"],
            env,
            project,
            code=1,
        )
        check(diagnostic in err, "missing optional dependency diagnostic")
        print(
            f"PASS {platform}/{cpu}: seven publish dry-runs, offline install, both aliases, exit codes, uninstall and missing dependency"
        )
        if platform in ("darwin", "linux"):
            print(
                "PASS native hook registration, CLI send, MCP pickup, relocation and provider byte restoration"
            )


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tarballs", type=Path)
    verify(parser.parse_args().tarballs.resolve())
