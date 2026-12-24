#!/bin/sh
# Signs the release checksums, called by `signs` in .goreleaser.yaml: sign-checksums.sh <file> <signature> <certificate>
# cosign (keyless) always; GPG (<file>.asc, for Linux repositories) only when GPG_FINGERPRINT is set.
# One script because open-source goreleaser has no conditional signatures. Any failure stops the release.
set -eu
cosign sign-blob --output-certificate="$3" --output-signature="$2" "$1" --yes
if [ -n "${GPG_FINGERPRINT:-}" ]; then
  gpg --batch --local-user "$GPG_FINGERPRINT" --armor --output "$1.asc" --detach-sign "$1"
fi
