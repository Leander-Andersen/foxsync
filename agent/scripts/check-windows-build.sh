#!/usr/bin/env bash
# Windows must keep compiling (DESIGN section 52). There is no Windows machine in the test run, so this is the
# guard that stops a Linux-only call (syscall.Kill, unix.*, /proc ...) from slipping into shared code:
#   - go build and go vet for GOOS=windows (every package, tests included, so *_test.go files must compile too)
#   - a linked windows/amd64 exe that really is a PE file for x86-64
# Run it from anywhere:  bash agent/scripts/check-windows-build.sh
set -eu
H="$(cd "$(dirname "$0")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
export PATH="$HOME/.local/go/bin:$PATH"
command -v go >/dev/null || { echo "check-windows-build: go not found" >&2; exit 1; }
cd "$AGENT"
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT

go build ./... || { echo "check-windows-build: go build failed for windows/amd64" >&2; exit 1; }
go vet ./... || { echo "check-windows-build: go vet failed for windows/amd64" >&2; exit 1; }
go build -trimpath -o "$OUT/foxsync.exe" ./cmd/foxsync || { echo "check-windows-build: linking foxsync.exe failed" >&2; exit 1; }

go build -trimpath -ldflags '-H=windowsgui' -o "$OUT/foxsyncw-real.exe" ./cmd/foxsync || { echo "check-windows-build: linking the windowsgui exe failed" >&2; exit 1; }
# foxsyncw.exe is a second release file linked with -H windowsgui (no console window): it must really be a GUI program
# (PE subsystem 2) and foxsync.exe a console program (3), or the logon task would flash a window / the CLI would not print
python3 -I - "$OUT/foxsync.exe" "$OUT/foxsyncw-real.exe" <<'PY'
import struct, sys
def subsystem(path):
    b = open(path, "rb").read(4096)
    pe = struct.unpack_from("<I", b, 0x3C)[0]
    return struct.unpack_from("<H", b, pe + 24 + 68)[0]
c, g = subsystem(sys.argv[1]), subsystem(sys.argv[2])
if (c, g) != (3, 2):
    sys.exit("PE subsystems are foxsync.exe=%d foxsyncw.exe=%d, expected 3 (console) and 2 (GUI)" % (c, g))
PY

python3 -I - "$OUT/foxsync.exe" <<'PY'
import struct, sys
b = open(sys.argv[1], "rb").read(4096)
if b[:2] != b"MZ":
    sys.exit("not a PE file (no MZ header)")
pe = struct.unpack_from("<I", b, 0x3C)[0]
if b[pe:pe + 4] != b"PE\0\0":
    sys.exit("no PE signature")
machine = struct.unpack_from("<H", b, pe + 4)[0]
if machine != 0x8664:
    sys.exit("PE machine is %#x, expected 0x8664 (x86-64)" % machine)
PY
echo "check-windows-build: ok (windows/amd64 builds, vets, and links a PE x86-64 executable)"
