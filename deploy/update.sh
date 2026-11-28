#!/bin/bash
# Update an FFC WFC server installed by vultr_setup.sh (/opt/wfc, user wwfc) to a newer commit. Run as root.
# Download, check the sha256 against deploy/SHA256SUMS of the SAME pinned commit, read it, then run (no pipe-to-shell):
#   C=<release commit sha>; R=https://raw.githubusercontent.com/totomam/wfc-server-FFC/$C/deploy
#   curl -fsSLO $R/update.sh && curl -fsSL $R/SHA256SUMS -o SHA256SUMS
#   sha256sum -c --ignore-missing SHA256SUMS
#   COMMIT=$C bash update.sh
# BRANCH / COMMIT override what is built (default: this branch's head). Keeps config.xml, the DB, balance/, package/.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root"; exit 1; }
BRANCH=${BRANCH:-release}   # release branch (FFC-DECOMP NET-17/18; human 2026-11-10: named `release`)
DIR=/opt/wfc
export PATH=$PATH:/usr/local/go/bin
[ -d $DIR/.git ] || { echo "$DIR missing: run vultr_setup.sh first"; exit 1; }
W() { sudo -u wwfc -H env PATH="$PATH" "$@"; }
# FFC-DECOMP REPO-08 (#219, AGPL-3.0): only a commit that anyone can download from the PUBLIC fork may run publicly.
# The unauthenticated GitHub API answers 404 for a private repo or an unpublished commit -> refuse. PUBLIC_REPO overrides.
published() {   # published SHA -> 0 if github.com/$PUBLIC_REPO serves that commit to anyone
  curl -fsS -o /dev/null -H "Accept: application/vnd.github+json" "https://api.github.com/repos/${PUBLIC_REPO:-totomam/wfc-server-FFC}/commits/$1"
}
OLD=$(W git -C $DIR rev-parse --short HEAD)
W git -C $DIR fetch -q origin "$BRANCH"
W git -C $DIR checkout -q "${COMMIT:-FETCH_HEAD}"
SHA=$(W git -C $DIR rev-parse HEAD)
published "$SHA" || { echo "REFUSED: $SHA is not on the public fork ${PUBLIC_REPO:-totomam/wfc-server-FFC} (push it there first: AGPL source duty)"; W git -C $DIR checkout -q "$OLD"; exit 1; }
(cd $DIR && W go build -o wwfc.new . && mv wwfc.new wwfc)
W mkdir -p $DIR/balance $DIR/boot $DIR/package $DIR/dlc $DIR/state $DIR/logs   # the sandboxed unit writes only these (NET-34)
if [ -f $DIR/payload/private-key.pem ]; then chown wwfc:wwfc $DIR/payload/private-key.pem; chmod 600 $DIR/payload/private-key.pem; fi
systemctl restart wwfc
sleep 3
echo "== updated $OLD -> $(W git -C $DIR log -1 --format='%h %s')"
echo "service: $(systemctl is-active wwfc)   (logs: journalctl -u wwfc -f)"
echo "package: $(ls -l $DIR/package/VDEE.bin 2>/dev/null || echo 'none yet (vanilla for everyone)')"
echo "table:   $(ls -l $DIR/balance/VDEE.bin 2>/dev/null || echo 'none yet (stock table)')"
