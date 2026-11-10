#!/usr/bin/env bash
# Makes the offline Ed25519 key that signs the Harbor installer archives.
#
#   scripts/gen-signing-key.sh [path]     path defaults to ./harbor-signing.key
#
# The private key file is written with mode 0600 and is never overwritten. Keep
# it OFF the server and out of git; scripts/build.sh reads it from the
# HARBOR_SIGNING_KEY environment variable. The public key is printed once: put
# it in HARBOR_SIGNING_PUBKEY on the server and write it down where you can
# compare it with what the installer shows (docs/signing.txt).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
KEY="${1:-harbor-signing.key}"
cd "$ROOT"

if [ -e "$KEY" ]; then
  echo "error: $KEY already exists. Replacing a key makes every earlier signature useless." >&2
  exit 1
fi

pub="$(go run ./scripts/signtool keygen "$KEY")"
echo "Private key written to $KEY (mode 0600). Back it up somewhere offline."
echo
echo "Public key (HARBOR_SIGNING_PUBKEY):"
echo "$pub"
