#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

if (( $# < 1 || $# > 2 )); then
    echo "Usage: build-release.sh VERSION [NEW_OUTPUT_DIRECTORY]" >&2
    exit 2
fi
version=${1#v}
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$ ]]; then
    echo "Expected a release version such as v0.1.0." >&2
    exit 2
fi
root=$(cd "$(dirname "$0")/.." && pwd)
output=${2:-"$root/dist/v$version"}
[[ $output == /* ]] || output="$PWD/$output"
if [[ -e $output || -L $output ]]; then
    echo "Output directory already exists: $output" >&2
    exit 1
fi
mkdir -p "$(dirname "$output")"
stage=$(mktemp -d "$(dirname "$output")/.cross-ping-build.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/archives"
notices=("$root/LICENSE" "$root/THIRD_PARTY_NOTICES.txt")

# Build the USTAR headers explicitly so the builder's ownership, timestamps
# and extended attributes never enter the release. Uses Python 3's standard library.
write_unix_archive() {
    python3 - "$1" "$2" "${notices[@]}" <<'PY'
import gzip
import os
import sys
import tarfile

binary, output, *notices = sys.argv[1:]
with open(output, "xb") as raw, gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as gz:
    with tarfile.open(fileobj=gz, mode="w|", format=tarfile.USTAR_FORMAT) as archive:
        program = tarfile.TarInfo("cross-ping")
        program.mode = 0o755
        with open(binary, "rb") as source:
            program.size = os.fstat(source.fileno()).st_size
            archive.addfile(program, source)

        alias = tarfile.TarInfo("crossping")
        alias.type = tarfile.SYMTYPE
        alias.mode = 0o755
        alias.linkname = program.name
        archive.addfile(alias)

        for path in notices:
            notice = tarfile.TarInfo(os.path.basename(path))
            notice.mode = 0o644
            with open(path, "rb") as source:
                notice.size = os.fstat(source.fileno()).st_size
                archive.addfile(notice, source)
PY
}

cd "$root"

# Go 1.26 is the last runtime for macOS 12. Use its standard-library JSON v2
# experiment with the same dependency versions. Keep the normal Go 1.27 build.
cp go.mod "$stage/macos.mod"
cp go.sum "$stage/macos.sum"
GOWORK=off go mod edit -modfile="$stage/macos.mod" -go=1.26.0

build_native() {
    if [[ $GOOS == darwin ]]; then
        GOTOOLCHAIN=go1.26.11 GOEXPERIMENT=jsonv2 go build -modfile="$stage/macos.mod" "$@"
    else
        go build "$@"
    fi
}

for os in darwin linux windows; do
    for arch in amd64 arm64; do
        name="cross-ping_${version}_${os}_${arch}"
        payload="$stage/$name"
        mkdir "$payload"
        binary=cross-ping
        [[ $os != windows ]] || binary=cross-ping.exe
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" GOFLAGS= GOWORK=off \
            build_native -trimpath -ldflags "-X main.version=$version -X github.com/Sunnyshinnny776/cross-ping/internal/update.archiveVersion=$version" -o "$payload/$binary" ./cmd/cross-ping
        if [[ $os == windows ]]; then
            printf '%s\r\n' '@echo off' '"%~dp0cross-ping.exe" %*' 'exit /b %errorlevel%' > "$payload/crossping.cmd"
            cp "${notices[@]}" "$payload/"
            (cd "$payload" && zip -q -X "$stage/archives/$name.zip" "$binary" crossping.cmd LICENSE THIRD_PARTY_NOTICES.txt)
        else
            write_unix_archive "$payload/$binary" "$stage/archives/$name.tar.gz"
        fi
    done
done

cd "$stage/archives"
if command -v sha256sum >/dev/null; then
    sha256sum cross-ping_* > SHA256SUMS
else
    shasum -a 256 cross-ping_* > SHA256SUMS
fi
# Reserve the destination after all six builds succeed. Move the manifest last.
mkdir "$output"
mv cross-ping_* "$output/"
mv SHA256SUMS "$output/"
echo "Built six release archives in $output"
