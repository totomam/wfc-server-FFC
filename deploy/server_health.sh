#!/bin/bash
# server_health.sh (FFC-DECOMP s144-online, tools/online/server_health.sh): READ-ONLY health report of the FFC WFC server, run ON the VPS (or by Claude through Remote Control).
#   bash server_health.sh            (DIR=/opt/wfc, DB wwfc via sudo -u postgres; DIR=... PSQL="psql -h ... -U ..." override)
# Prints one line per check, "OK" / "WARN" / "FAIL"; exit 1 if any FAIL, 2 if only WARNs. Changes nothing.
# Checks: service, listening ports (HOSTING.md section 2), conntest, package manifests (counter, days to expiry: re-sign
# before it runs out, HUMAN_GUIDE step 11), allowedGameCodes, results of the last 24 h, errors in the last 24 h, disk.
DIR=${DIR:-/opt/wfc}
PSQL=${PSQL:-sudo -u postgres psql wwfc}
fails=0; warns=0
ok()   { echo "OK    $*"; }
warn() { echo "WARN  $*"; warns=$((warns + 1)); }
fail() { echo "FAIL  $*"; fails=$((fails + 1)); }

if command -v systemctl >/dev/null && systemctl list-unit-files wwfc.service >/dev/null 2>&1; then
  st=$(systemctl is-active wwfc 2>/dev/null); [ "$st" = active ] && ok "service wwfc active" || fail "service wwfc: $st (journalctl -u wwfc -n 50)"
else
  pgrep -x wwfc >/dev/null && ok "wwfc process running (no systemd unit)" || fail "wwfc not running"
fi

if command -v ss >/dev/null; then
  L=$(ss -Htuln 2>/dev/null)
  for p in tcp:80 udp:27900 udp:27901 tcp:28910 tcp:29900 tcp:29901 tcp:29920; do
    proto=${p%%:*}; port=${p##*:}
    echo "$L" | grep -E "^$proto" | grep -qE "[:.]$port\b" && ok "listening $proto/$port" || fail "not listening $proto/$port"
  done
  echo "$L" | grep -qE "^tcp.*[:.]443\b" && ok "listening tcp/443 (HTTPS for unpatched players)" || warn "tcp/443 not listening: unpatched carts cannot log in (HUMAN_GUIDE step 10)"
  for p in 29998 29999 8090; do
    echo "$L" | grep -E "[:.]$p\b" | grep -vqE "127\.0\.0\.1|\[::1\]" && fail "port $p reachable from outside (must bind 127.0.0.1)"
  done
fi

code=$(curl -s -o /dev/null -w '%{http_code}' -m 5 -H 'Host: conntest.nintendowifi.net' http://127.0.0.1/ 2>/dev/null)
[ "$code" = 200 ] && ok "conntest answers 200" || fail "conntest answered '$code'"

if ls "$DIR"/boot/VDEE*.bin >/dev/null 2>&1; then
  for m in "$DIR"/boot/VDEE*.bin; do
    python3 - "$m" <<'PY'; case $? in 0) ;; 1) warns=$((warns + 1));; *) fails=$((fails + 1));; esac
import struct, sys, time, calendar
p = sys.argv[1]; b = open(p, "rb").read(64)
counter = struct.unpack_from("<I", b, 8)[0]; exp = struct.unpack_from("<I", b, 36)[0]
name = p.rsplit("/", 1)[-1]
if exp == 0:
    print("OK    package %s counter %d, never expires (recovery key)" % (name, counter)); sys.exit(0)
left = (exp + calendar.timegm((2000, 1, 1, 0, 0, 0)) - time.time()) / 86400
tag = "OK   " if left > 14 else ("WARN " if left > 0 else "FAIL ")
print("%s package %s counter %d expires in %.0f days%s" % (tag, name, counter, left,
      "" if left > 14 else ": re-sign now (HUMAN_GUIDE step 11)"))
sys.exit(0 if left > 14 else 1 if left > 0 else 3)
PY
  done
else
  warn "no package in $DIR/boot: everyone plays unmodded (upload one: HUMAN_GUIDE step 6)"
fi

grep -q "<allowedGameCodes>VDE</allowedGameCodes>" "$DIR/config.xml" 2>/dev/null && ok "allowedGameCodes = VDE" \
  || warn "allowedGameCodes not set to VDE in $DIR/config.xml (other games can log in; HUMAN_GUIDE step 3)"

q() { $PSQL -At -c "$1" 2>/dev/null; }
if r=$(q "select count(*) from users"); then
  ok "database: $r accounts"
  r=$(q "select coalesce(status,'?')||' '||count(*) from match_results where created_at > now() - interval '24 hours' group by coalesce(status,'?') order by 1" | tr '\n' ',' | sed 's/,$//')
  ok "results last 24 h: ${r:-none}"
  d=$(q "select count(*) from match_results where created_at > now() - interval '24 hours' and status in ('disputed','mismatch')")
  [ "${d:-0}" -gt 0 ] 2>/dev/null && warn "$d disputed/mismatched results in 24 h (admin panel Matches tab)"
else
  fail "database query failed ($PSQL)"
fi

if command -v journalctl >/dev/null && systemctl list-unit-files wwfc.service >/dev/null 2>&1; then
  e=$(journalctl -u wwfc --since "-24h" --no-pager 2>/dev/null | grep -cE "panic|E\[|Error")
  [ "$e" -lt 50 ] && ok "errors in log last 24 h: $e" || warn "errors in log last 24 h: $e (journalctl -u wwfc --since -24h | grep -E 'panic|E\[')"
  r=$(journalctl -u wwfc --since "-24h" --no-pager 2>/dev/null | grep -c "Rejected status")
  [ "$r" -eq 0 ] && ok "no rejected GP status in 24 h" || warn "$r rejected GP status lines in 24 h"
fi

use=$(df -P "$DIR" 2>/dev/null | awk 'NR==2 {print $5}' | tr -d %)
[ -n "$use" ] && { [ "$use" -lt 85 ] && ok "disk $use % used" || warn "disk $use % used"; }

echo "== $fails FAIL, $warns WARN"
[ $fails -gt 0 ] && exit 1; [ $warns -gt 0 ] && exit 2; exit 0
