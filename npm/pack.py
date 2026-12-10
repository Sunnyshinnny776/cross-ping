#!/usr/bin/env python3
"""Pack the seven npm tarballs from an existing cross-ping release build."""

import argparse
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parent
NOTICES = ["LICENSE", "THIRD_PARTY_NOTICES.txt"]
TARGETS = [
    (os, cpu, goos, goarch)
    for os, goos in (("darwin", "darwin"), ("linux", "linux"), ("win32", "windows"))
    for cpu, goarch in (("x64", "amd64"), ("arm64", "arm64"))
]


def require(condition, message):
    if not condition:
        raise ValueError(message)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def archive_payload(archive, binary):
    alias = "crossping.cmd" if archive.suffix == ".zip" else "crossping"
    members = sorted([binary, alias, *NOTICES])

    def check_notices(read):
        for name in NOTICES:
            require(read(name) == (ROOT.parent / name).read_bytes(), f"outdated {name}: {archive}")

    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive) as src:
            require(sorted(src.namelist()) == members, f"unexpected members: {archive}")
            check_notices(src.read)
            return src.read(binary)
    with tarfile.open(archive, "r:gz") as src:
        require(sorted(src.getnames()) == members, f"unexpected members: {archive}")
        check_notices(lambda name: src.extractfile(name).read())
        entry = src.getmember(binary)
        alias = src.getmember("crossping")
        require(
            entry.isfile() and entry.mode & 0o111 and alias.issym() and alias.linkname == binary,
            f"invalid executable or alias: {archive}",
        )
        return src.extractfile(entry).read()


def pack(archives, output):
    require(not output.exists(), f"output already exists: {output}")
    main = json.loads((ROOT / "cross-ping/package.json").read_text())
    version = main["version"]
    expected_deps = {f"cross-ping-{goos}-{cpu}": version for _, cpu, goos, _ in TARGETS}
    require(
        main["optionalDependencies"] == expected_deps, "optional dependencies must pin all six targets"
    )
    records = (archives / "SHA256SUMS").read_text().splitlines()
    sums = dict(line.split("  ", 1)[::-1] for line in records)
    names = {
        f"cross-ping_{version}_{goos}_{goarch}." + ("zip" if os == "win32" else "tar.gz")
        for os, _, goos, goarch in TARGETS
    }
    require(len(records) == len(names) and set(sums) == names, "unexpected SHA256SUMS contents")
    require(
        {p.name for p in archives.iterdir()} == names | {"SHA256SUMS"}, "release archive set mismatch"
    )
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        stage = Path(tmp)
        tarballs = stage / "tarballs"
        tarballs.mkdir()
        for name in [*expected_deps, main["name"]]:
            pkg = stage / name
            pkg.mkdir()
            manifest = json.loads((ROOT / name / "package.json").read_text())
            require(
                manifest["name"] == name and manifest["version"] == version,
                f"mixed package versions: {name}",
            )
            require(not manifest.get("scripts"), f"unexpected package scripts: {name}")
            (pkg / "bin").mkdir()
            for notice in NOTICES:
                shutil.copyfile(ROOT.parent / notice, pkg / notice)
            if name == main["name"]:
                binpath = "bin/cross-ping.cjs"
                shutil.copyfile(ROOT / name / binpath, pkg / binpath)
                for readme in ("README.md", "README.zh-CN.md"):
                    shutil.copyfile(ROOT.parent / readme, pkg / readme)
                allowed = {"package.json", *NOTICES, "README.md", "README.zh-CN.md", binpath}
            else:
                goos, cpu = name.split("-")[-2:]
                os = "win32" if goos == "windows" else goos
                require(manifest["os"] == [os] and manifest["cpu"] == [cpu], f"wrong platform: {name}")
                goarch = "amd64" if cpu == "x64" else cpu
                binary = "cross-ping.exe" if os == "win32" else "cross-ping"
                binpath = "bin/" + binary
                archive = archives / (
                    f"cross-ping_{version}_{goos}_{goarch}." + ("zip" if os == "win32" else "tar.gz")
                )
                require(
                    digest(archive.read_bytes()) == sums[archive.name], f"checksum mismatch: {archive}"
                )
                payload = archive_payload(archive, binary)
                (pkg / binpath).write_bytes(payload)
                manifest["sha256"] = digest(payload)
                info = json.loads(
                    subprocess.check_output(["go", "version", "-m", "-json", pkg / binpath])
                )
                settings = {v["Key"]: v["Value"] for v in info["Settings"]}
                require(
                    info["Path"] == "github.com/Sunnyshinnny776/cross-ping/cmd/cross-ping"
                    and (settings["GOOS"], settings["GOARCH"]) == (goos, goarch),
                    f"wrong native payload: {archive}",
                )
                allowed = {"package.json", *NOTICES, binpath}
            (pkg / binpath).chmod(0o755)
            (pkg / "package.json").write_text(json.dumps(manifest, indent=2) + "\n")
            (report,) = json.loads(
                subprocess.check_output(
                    ["npm", "pack", "--json", "--ignore-scripts", "--pack-destination", str(tarballs)],
                    cwd=pkg,
                )
            )
            require({f["path"] for f in report["files"]} == allowed, f"unexpected pack list: {name}")
            tgz = tarballs / report["filename"]
            with tarfile.open(tgz, "r:gz") as packed:
                members = packed.getmembers()
                require(
                    len(members) == len(allowed)
                    and {m.name for m in members} == {"package/" + f for f in allowed},
                    f"unexpected tarball members: {name}",
                )
                for m in members:
                    require(
                        m.isfile() and packed.extractfile(m).read() == (pkg / m.name[8:]).read_bytes(),
                        f"packed bytes differ: {m.name}",
                    )
                require(
                    packed.getmember("package/" + binpath).mode & 0o111,
                    f"missing execute bit: {binpath}",
                )
            print(tgz.name, flush=True)
        tarballs.rename(output)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archives", type=Path)
    parser.add_argument("new_output_directory", type=Path)
    args = parser.parse_args()
    try:
        pack(args.archives.resolve(), args.new_output_directory.resolve())
    except (
        ValueError,
        OSError,
        subprocess.CalledProcessError,
        tarfile.TarError,
        zipfile.BadZipFile,
    ) as e:
        parser.exit(1, f"npm packaging failed: {e}\n")
