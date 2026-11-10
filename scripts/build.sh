#!/usr/bin/env bash
# Builds the web app, the Harbor server and the agent installers into dist/.
#
#   scripts/build.sh [version]       version defaults to "dev"
#
# Outputs:
#   dist/harbor-server-<os>-<arch>
#   dist/<os>-<arch>/harbor-agent(.exe), harbor-setup(.exe)
#   dist/downloads/harbor-<os>-<arch>.zip|.tar.gz   what the server hands to parents
#
# The darwin programs use cgo, so it must be built on a Mac.
set -euo pipefail

VERSION="${1:-${VERSION:-dev}}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DIST="$ROOT/dist"
cd "$ROOT"

# Every archive is signed with an offline Ed25519 key (see docs/signing.txt). The
# install scripts refuse an archive the server's published key does not verify,
# so a build without a key is only for development and must be asked for.
SIGN=0
if [ -n "${HARBOR_SIGNING_KEY:-}" ]; then
  if [ ! -f "$HARBOR_SIGNING_KEY" ]; then
    echo "error: HARBOR_SIGNING_KEY ($HARBOR_SIGNING_KEY) is not a file. Make a key with scripts/gen-signing-key.sh." >&2
    exit 1
  fi
  SIGN=1
elif [ "${HARBOR_ALLOW_UNSIGNED:-}" = 1 ]; then
  echo "WARNING: HARBOR_ALLOW_UNSIGNED=1, the archives will NOT be signed. Do not deploy them." >&2
else
  echo "error: HARBOR_SIGNING_KEY is not set, so the installer archives cannot be signed." >&2
  echo "       Point it at your private key file (scripts/gen-signing-key.sh makes one)," >&2
  echo "       or set HARBOR_ALLOW_UNSIGNED=1 for a development build." >&2
  exit 1
fi

rm -rf "$DIST"
mkdir -p "$DIST/downloads"

echo "==> web app"
(cd web && npm ci && npm run build)

echo "==> server"
for target in linux/amd64 linux/arm64 darwin/arm64; do
  os="${target%/*}"; arch="${target#*/}"
  echo "    harbor-server $os/$arch"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" \
    -o "$DIST/harbor-server-$os-$arch" ./cmd/server
done

readme() { # os exe
  local os="$1" setup="$2" prefix=""
  [ "$os" = darwin ] && prefix="sudo ./"
  [ "$os" = windows ] && prefix=".\\"
  cat <<EOF
Harbor $VERSION

Install this on your child's computer. You need to be an administrator.

1. Unpack this archive into a folder and open a terminal there.
   On Windows use PowerShell started with Run as administrator.
2. Get the server address and pairing code from the Harbor app on your phone.
3. Run:

   ${prefix}${setup} install --server https://YOUR-SERVER --code YOUR-CODE

To check on it later:  ${prefix}${setup} status
To remove Harbor:      ${prefix}${setup} uninstall
EOF
}

echo "==> agent and setup"
for target in windows/amd64 windows/arm64 darwin/arm64 darwin/amd64; do
  os="${target%/*}"; arch="${target#*/}"
  out="$DIST/$os-$arch"
  ext=""; agent_flags="-s -w -X main.version=$VERSION"; cgo=0
  if [ "$os" = windows ]; then
    ext=".exe"; agent_flags="-s -w -H=windowsgui -X main.version=$VERSION"
  else
    cgo=1
  fi
  echo "    $os/$arch"
  mkdir -p "$out"
  CGO_ENABLED=$cgo GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "$agent_flags" -o "$out/harbor-agent$ext" ./cmd/agent
  CGO_ENABLED=$cgo GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$out/harbor-setup$ext" ./cmd/setup
  readme "$os" "harbor-setup$ext" > "$out/README.txt"

  name="harbor-$os-$arch"
  if [ "$os" = windows ]; then
    archive="$name.zip"
    (cd "$out" && zip -q -9 "$DIST/downloads/$archive" "harbor-setup$ext" "harbor-agent$ext" README.txt)
  else
    archive="$name.tar.gz"
    tar -czf "$DIST/downloads/$archive" -C "$out" "harbor-setup$ext" "harbor-agent$ext" README.txt
  fi
  if [ "$SIGN" = 1 ]; then
    go run ./scripts/signtool sign "$HARBOR_SIGNING_KEY" "$DIST/downloads/$archive"
  fi
done

echo "==> done"
ls -l "$DIST/downloads"
if [ "$SIGN" = 1 ]; then
  echo
  echo "Archives are signed. Set this on the server (HARBOR_SIGNING_PUBKEY) and show it in the app:"
  go run ./scripts/signtool pubkey "$HARBOR_SIGNING_KEY"
fi
