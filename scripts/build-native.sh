#!/usr/bin/env bash
# Optional Linux/amd64 transport profile matching the audited 1.5.28 sample.
# This builds a pinned, unreleased Go source revision without replacing Go.
set -euo pipefail

AGP_NATIVE_MODE="${1:-build}"
case "$AGP_NATIVE_MODE" in
  build|test|probe) ;;
  *) echo 'Usage: scripts/build-native.sh [build|test|probe]' >&2; exit 2 ;;
esac
if [[ "$(uname -s)" != Linux || "$(uname -m)" != x86_64 ]]; then
  echo 'The audited native transport build requires a Linux/amd64 build host.' >&2
  exit 2
fi

AGP_NATIVE_REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
AGP_NATIVE_COMMIT=747bcf6f41386dd1d2338bb8a0aad2301cc614b9
AGP_NATIVE_SHA256=dea9e3f6f62e5ef5640ebd32257ccbf395d120a8c898253d7176a0e2d48eca93
AGP_NATIVE_CACHE_DIR="${AGP_NATIVE_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/antigravity-protocol/native-go}"
AGP_NATIVE_JOBS="${AGP_NATIVE_JOBS:-4}"
mkdir -p "$AGP_NATIVE_CACHE_DIR"
AGP_NATIVE_CACHE_DIR="$(cd "$AGP_NATIVE_CACHE_DIR" && pwd)"
AGP_NATIVE_SOURCE="$AGP_NATIVE_CACHE_DIR/go-$AGP_NATIVE_COMMIT"
AGP_NATIVE_GO="$AGP_NATIVE_SOURCE/bin/go"
if [[ -n "${AGP_GO:-}" ]]; then
  AGP_NATIVE_BOOTSTRAP_GO="$AGP_GO"
elif [[ -n "${GOROOT_BOOTSTRAP:-}" ]]; then
  AGP_NATIVE_BOOTSTRAP_GO="$GOROOT_BOOTSTRAP/bin/go"
else
  AGP_NATIVE_BOOTSTRAP_GO="$(command -v go)"
fi
AGP_NATIVE_BOOTSTRAP_ROOT="$(env -u GOROOT "$AGP_NATIVE_BOOTSTRAP_GO" env GOROOT)"

python3 - "$AGP_NATIVE_CACHE_DIR" "$AGP_NATIVE_COMMIT" "$AGP_NATIVE_SHA256" <<'PY'
import hashlib
from pathlib import Path
import sys
import tarfile
import urllib.request

cache, commit, expected = Path(sys.argv[1]), sys.argv[2], sys.argv[3]
archive = cache / ("go-" + commit + ".tar.gz")
if not archive.exists():
    url = "https://codeload.github.com/golang/go/tar.gz/" + commit
    temporary = archive.with_suffix(".download")
    try:
        with urllib.request.urlopen(url, timeout=60) as response, temporary.open("wb") as output:
            while block := response.read(1024 * 1024):
                output.write(block)
        temporary.replace(archive)
    finally:
        temporary.unlink(missing_ok=True)
actual = hashlib.sha256(archive.read_bytes()).hexdigest()
if actual != expected:
    raise SystemExit("Pinned Go archive SHA-256 mismatch: " + actual)
source = cache / ("go-" + commit)
if not source.exists():
    # The exact archive is authenticated by the pinned digest above. These
    # checks additionally constrain every archive member to its source tree.
    with tarfile.open(archive) as contents:
        for member in contents.getmembers():
            path = Path(member.name)
            if path.is_absolute() or ".." in path.parts or not path.parts or path.parts[0] != source.name:
                raise SystemExit("Unsafe path in pinned Go archive")
        contents.extractall(cache)
version = "devel go1.28-" + commit + "\n"
version_file = source / "VERSION"
if version_file.exists() and version_file.read_text() != version:
    raise SystemExit("Cached Go source VERSION differs from the pinned profile")
version_file.write_text(version)
PY

if [[ ! -x "$AGP_NATIVE_GO" ]]; then
  (
    cd "$AGP_NATIVE_SOURCE/src"
    env -u GOROOT -u GOOS -u GOARCH -u GOEXPERIMENT -u GODEBUG \
      GOROOT_BOOTSTRAP="$AGP_NATIVE_BOOTSTRAP_ROOT" \
      GOTOOLCHAIN=local GOMAXPROCS="$AGP_NATIVE_JOBS" GOFLAGS="-p=$AGP_NATIVE_JOBS" \
      ./make.bash
  )
fi

AGP_NATIVE_PROFILE_DIR="$(mktemp -d "$AGP_NATIVE_CACHE_DIR/profile.XXXXXXXX")"
trap 'rm -rf "$AGP_NATIVE_PROFILE_DIR"' EXIT
cp "$AGP_NATIVE_REPO/go.mod" "$AGP_NATIVE_PROFILE_DIR/native.mod"
cp "$AGP_NATIVE_REPO/go.sum" "$AGP_NATIVE_PROFILE_DIR/native.sum"
export GOTOOLCHAIN=local GOEXPERIMENT=boringcrypto CGO_ENABLED=1 GOOS=linux GOARCH=amd64
export GOMAXPROCS="$AGP_NATIVE_JOBS"
unset GOROOT GODEBUG
export GOFLAGS="-p=$AGP_NATIVE_JOBS -modfile=$AGP_NATIVE_PROFILE_DIR/native.mod"
cd "$AGP_NATIVE_REPO"
"$AGP_NATIVE_GO" mod edit -godebug=default=go1.28

if [[ "$AGP_NATIVE_MODE" == test ]]; then
  AGP_EXPECT_NATIVE_TLS=1 "$AGP_NATIVE_GO" test ./...
else
  AGP_EXPECT_NATIVE_TLS=1 "$AGP_NATIVE_GO" test ./internal/wire -run '^TestNativeTLSProfile$' -count=1
  if [[ "$AGP_NATIVE_MODE" == probe ]]; then
    AGP_NATIVE_OUTPUT="${AGP_NATIVE_OUTPUT:-$AGP_NATIVE_REPO/dist/native-transport-probe.test}"
    mkdir -p "$(dirname "$AGP_NATIVE_OUTPUT")"
    "$AGP_NATIVE_GO" test -c -o "$AGP_NATIVE_OUTPUT" ./internal/wire
  else
    AGP_NATIVE_OUTPUT="${AGP_NATIVE_OUTPUT:-$AGP_NATIVE_REPO/dist/antigravity-protocol-linux-amd64-native}"
    mkdir -p "$(dirname "$AGP_NATIVE_OUTPUT")"
    AGP_NATIVE_VERSION="${AGP_NATIVE_VERSION:-dev-native}"
    AGP_NATIVE_GIT_COMMIT="${AGP_NATIVE_GIT_COMMIT:-unknown}"
    AGP_NATIVE_BUILD_DATE="${AGP_NATIVE_BUILD_DATE:-}"
    for AGP_NATIVE_METADATA in "$AGP_NATIVE_VERSION" "$AGP_NATIVE_GIT_COMMIT" "$AGP_NATIVE_BUILD_DATE"; do
      if [[ ! "$AGP_NATIVE_METADATA" =~ ^[A-Za-z0-9._+:/-]*$ ]]; then
        echo 'Native build version, commit, and date must use alphanumeric or . _ + : / - characters.' >&2
        exit 2
      fi
    done
    "$AGP_NATIVE_GO" build -trimpath \
      -ldflags="-X=main.version=$AGP_NATIVE_VERSION -X=main.commit=$AGP_NATIVE_GIT_COMMIT -X=main.buildDate=$AGP_NATIVE_BUILD_DATE" \
      -o "$AGP_NATIVE_OUTPUT" ./cmd/antigravity-protocol
  fi
  printf 'Native profile output: %s\nPinned compiler: %s\n' "$AGP_NATIVE_OUTPUT" "$AGP_NATIVE_GO"
fi
