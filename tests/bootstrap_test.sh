#!/bin/sh
set -eu
root=$(CDPATH='' cd "$(dirname "$0")/.." && pwd)
t=$(mktemp -d); trap 'rm -rf "$t"' 0
mkdir -p "$t/bin" "$t/assets" "$t/tmp"
cat >"$t/bin/id" <<'SCRIPT'
#!/bin/sh
echo 0
SCRIPT
cat >"$t/bin/uname" <<'SCRIPT'
#!/bin/sh
case "$1" in -s) echo Linux;; -m) echo "$FAKE_ARCH";; esac
SCRIPT
cat >"$t/bin/wget" <<'SCRIPT'
#!/bin/sh
[ "$1" = -q ] && [ "$2" = -O ] || exit 1
cp "$FAKE_ASSETS/${4##*/}" "$3"
SCRIPT
cat >"$t/assets/djhaibao-linux-amd64" <<'SCRIPT'
#!/bin/sh
[ "$1" = setup ] && echo BOOTSTRAP_STARTED
SCRIPT
cp "$t/assets/djhaibao-linux-amd64" "$t/assets/djhaibao-linux-arm64"
(cd "$t/assets" && sha256sum djhaibao-linux-amd64 djhaibao-linux-arm64 > SHA256SUMS)
chmod +x "$t/bin/"*
export PATH="$t/bin:$PATH" FAKE_ASSETS="$t/assets" TMPDIR="$t/tmp"
for arch in x86_64 aarch64; do
  FAKE_ARCH=$arch; export FAKE_ARCH
  sh "$root/install.sh" > "$t/output"
  grep -q BOOTSTRAP_STARTED "$t/output"
  [ -z "$(ls -A "$t/tmp")" ] || { echo 'temporary files not cleaned' >&2; exit 1; }
done
printf 'modified\n' >> "$t/assets/djhaibao-linux-amd64"
FAKE_ARCH=x86_64; export FAKE_ARCH
if sh "$root/install.sh" > "$t/output" 2>&1; then echo 'checksum mismatch accepted' >&2; exit 1; fi
if grep -q BOOTSTRAP_STARTED "$t/output"; then echo 'modified binary was executed' >&2; exit 1; fi
[ -z "$(ls -A "$t/tmp")" ] || { echo 'temporary files not cleaned after failure' >&2; exit 1; }
FAKE_ARCH=armv7l; export FAKE_ARCH
if sh "$root/install.sh" > "$t/output" 2>&1; then echo 'unsupported architecture accepted' >&2; exit 1; fi
echo 'bootstrap tests passed: amd64, arm64, checksum, cleanup, unsupported CPU'
