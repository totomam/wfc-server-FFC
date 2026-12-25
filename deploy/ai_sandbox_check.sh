#!/bin/bash
# Batch 90: run the battle bot's AI once under the installed wwfc unit's own sandbox (its User, syscall filters and
# architectures, protections), as a match would start it: prlimit + nice, FFC_SERVE=1, one team request. Exit 0 when
# it answers a team, 1 otherwise. Ops runs it before an install and after any change to the unit, the simulator or
# the pack (the first live bot match failed on exactly this: the AI could not start inside the unit).
#   ai_sandbox_check.sh [SIM] [PACK]   (defaults: the live battle_bot_sim / battle_bot_pack paths)
set -u
SIM=${1:-/opt/ffc-replay/ffc_replay115}
PACK=${2:-/opt/ffc-replay/ffc_replay_usa.pack2}
props=()
for k in User NoNewPrivileges ProtectSystem PrivateTmp PrivateDevices MemoryDenyWriteExecute RestrictNamespaces \
         LockPersonality RestrictRealtime RestrictSUIDSGID SystemCallArchitectures SystemCallErrorNumber; do
  v=$(systemctl show -p "$k" --value wwfc)
  [ -n "$v" ] && props+=(-p "$k=$v")
done
# SystemCallFilter is shown resolved (a long list); pass the unit's own settings instead.
while read -r line; do props+=(-p "$line"); done < <(systemctl cat wwfc | grep -E '^SystemCallFilter=')
req='{"op":"team","side":1,"rows":[2,138,159],"kaseki":[904,904,904],"rank":20,"formation":0,"name":"check","seed":1,"team_skill":1}'
out=$(printf '%s\n{"op":"quit"}\n' "$req" | systemd-run --quiet --wait --pipe "${props[@]}" -E FFC_SERVE=1 -E "FFC_ROM=$PACK" \
  /usr/bin/prlimit --as=536870912 -- /usr/bin/nice -n 19 "$SIM" 2>&1)
if grep -q '"type":"team"' <<<"$out"; then
  echo "AI sandbox check OK: $SIM"
  exit 0
fi
echo "AI sandbox check FAILED: $SIM"
head -5 <<<"$out"
exit 1
