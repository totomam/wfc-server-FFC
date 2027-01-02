# wfc-server-FFC

Fork of [WiiLink24/wfc-server](https://github.com/WiiLink24/wfc-server) (AGPL-3.0, see LICENSE) to host
**Fossil Fighters: Champions** (VDEE, GameSpy `dental2ds`) online: regular PvP and Team Plaza.

The branch `release` is what runs. It began as upstream `main` + two FFC patches and has grown far past them (this file is the guide):
1. `nas`: fix the `/pr` name check for DS games (any DS game).
2. `sake`: Team Plaza support (Sake ops, tables `dental2ds/tbl_main_na` (US) and `dental2ds/tbl_main` (Japan), one shared Plaza: `sake/ffc_plaza_shared.go`, off with `plaza_separate` in ffc_match.json; `plaza_fill` = how many teams a search is filled up to, 0 = 24; teams the player has not battled yet come first, and the added ones take turns per player and day (batch 186); game ID 3026).

Admin API (`/api/ffc/admin/*`, `/api/ban` ...): GET sends the apiSecret in header `X-API-Secret` (no `?secret=`),
POST in that header or the JSON `"secret"`; 10 failed auths/min per IP -> 429. Keep it behind an SSH tunnel.

Personal data (NET-22; batch 28, owner: "I agree with your suggestions"): `wwfc purge [days]` (daily cron from
deploy/vultr_setup.sh) clears IP addresses (profiles' last IP, IPs in the event log, restore-request IPs) older than
`personalDataRetentionDays` (config.xml, default 365 = 1 year, human decision 2026-11-10). Friend codes, in-game names,
raw battle reports, device IDs and ownership checks are kept for good; country counts stay daily totals only, never a
precise location;
webhooks never carry IPs, device IDs or friend codes (logging/webhook.go).
The same command also clears old rows of `ffc_net_history` (30 days) and `ffc_console_checks`. For a deletion request,
`wwfc delete-console-check <profile id>` removes one console's row from the latter.
Restore page contact (batch 28, owner: "Instead of a mod it has to be specifically me"; "My username is @totomam"):
/ffc/restore_fc tells players to "message @totomam in our Discord" (config.xml `ownerContactName`, default
`@totomam`; plain text, put in with textContent) plus the invite link, instead of asking a mod or posting the R-code.
Player patch page (api/ffc_patch.go; unlisted, no login): `/ffc/patch` (folder config.xml `ffcPatchDir`, default
`ffc_patch`): exactly one *.xdelta/*.bps/*.ips regular file (no symlink, <= 16 MiB) plus optional notes.txt (put the
base ROM SHA-1 there), else 404; the file is served at `/ffc/patch/<name>`. There is no Japanese patch any more: US and
JP players meet through the relay ("Cross-region relay" below), unpatched.

Tests: `go test ./...` (the database tests are skipped unless `FFC_TEST_PG=1`; `FFC_TEST_PG_ADDR` = a throwaway Postgres); game-side conformance test and docs live in the FFC decomp repo (`docs/online/`).
Plan, hosting needs and open items (DS HTTPS certificate): FFC decomp `docs/online/BACKUP_WIILINK.md`.
Never commit keys or certificates to this repo.

## Public stats API (leaderboard, ffc-decomp ROADMAP #21-#27, #32, #67)
Read-only JSON on the NAS HTTP port, no auth, CORS `*`; computed on read from `match_results` (package `ffcstats`):
- `/api/ffc/leaderboard?min=N` -- W/L/D + Elo (start 1000, K 32, draw 0.5, chronological replay), rank.
- `/api/ffc/vivosaurs` -- pick-rate + win-rate per creature id. `/api/ffc/h2h?a=PID&b=PID` -- head-to-head.
- `/api/ffc/matches?pid=PID&limit=N` -- match log, newest first. `/api/ffc/seasons` -- seasons.tsv.
- `/api/ffc/teams?min=N&limit=N` -- team compositions (creature-id set) + creature pairs: picks, W/L/D, rates (#24).
- `/api/ffc/balance?top=N` -- matches grouped by rules version (`match_ver`: 90 vanilla, else table+package crc), first/last match + vivosaur rates per version: the effect of each published table (#29).
- Common: `season=<id>|current` or `from`/`to=YYYY-MM-DD` (UTC, `to` exclusive); `queue=modded|vanilla`;
  `status=all` also counts `single`/`mismatch` rows (default: only `confirmed` = both consoles agreed).
- Seasons / resets: `seasons.tsv` in the server's working directory, lines `<id>\t<name>\t<YYYY-MM-DD start>`
  (example `seasons.example.tsv`); a season ends where the next starts. No file = no seasons (all-time only).

## Match alerts + webhook feed (ffc-decomp ROADMAP #28, #66)
- Every stored report logs `Match result <id> <status>`; a contradicting pair also logs a WARN `MISMATCH on <field>`.
- Events (config.xml `<eventReporting><discord><webhook><eventTypes>`, or `all`): `match_result` once per match when
  the 2nd console confirms it (players, result, queue, teams); `match_mismatch` when the reports disagree (+ field,
  second reporter). A lone (`single`) report sends nothing.
- Admin list: `GET /api/ffc/admin/flagged?status=mismatch|single|both&days=30&limit=100` ->
  flagged rows (newest first, which side reported) + mismatch count per profile. Act with `/api/ban` (reason required).

## Online-friends feed (ffc-decomp ROADMAP #56)
- Events `player_online` (login done) and `player_offline` (connection closed): player name, friend code, the
  player's mutual friends online now (names), players online now, game; offline adds `Online for` (e.g. `1h05m`).
  No IP address (unlike upstream `logged_in`/`logged_out`), so safe for a public Discord channel.
- Off by default: add `<event>player_online</event>` and `<event>player_offline</event>` to a webhook's
  `<eventTypes>` (best a separate webhook/channel, e.g. #who-is-online). Don't use `all` for a public channel: it sends every event
  (only IP fields are always left out).

## Local PvE on matchmaking timeout (ffc-decomp ROADMAP #102 local variant)
- Modded ROM (s111+): when Battle with Anyone finds nobody (~100 s), the game starts the stock Team Plaza battle
  against record id `0x7FFFFF00` (2147483392). GetSpecificRecords for it returns a random server-made team (owner
  999000001: `online_ghost.py` ghosts / bosses) or, if none, a random other player's team; its recordid is
  rewritten so nothing real is rated. RateRecord on it stores nothing (no ranking, no ghost rating), logs
  `PvE result` and sends the webhook event `pve_result` (add it to `<eventTypes>` to post it).

## Live counter + admin dashboard (ffc-decomp ROADMAP #30, #33, #72)
- `GET /api/ffc/online` (public, counts only): `online` (logged in), `matchmaking` (QR2 sessions), `in_battle`,
  `modded` / `vanilla` (QR2 `dwc_mver` != / == 90). For a web/Discord widget (#39).
- `GET /api/ffc/admin/dashboard?days=14`: online players (pid, name, GP status), match activity
  (per UTC hour + per day, queue split, status counts, peak hour), matches in 24 h, mismatch count per profile.

## Other pages and routes
- `/ffc/crossplay` (English and Japanese) explains US-Japan play and converts a friend code to the other version with
  `GET /api/ffc/crosscode?code=` (503 `cross_region_off` while cross-region play is not open to everyone).
- Public pages: `/ffc/errors` (error codes), `/ffc/bans` (ban lookup), `/ffc/privacy`, `/ffc/restore_fc`.
- Public JSON: `/api/ffc/health` (up, database, online counts, running commit), `/api/stats`.
- Admin (admin key), under `/api/ffc/admin/`: `matches`, `bans`, `alts` (consoles that share a console or network),
  `lockdown` (admit only known consoles until the next start), `table`, `ui` (read-only page),
  `restore_fc/requests`, `restore_fc/rejections`.
- `config.xml` keys that the example leaves out: `serverName` (name on the server's own error pages),
  `lockdownNewConsoles` (the same switch as `lockdown`, read at start), and for Wii games only
  `allowMultipleDeviceIDs` (`never`, `SameIPAddress` or `always`) and `allowConnectWithoutDeviceID`.

## Web presence widget (ffc-decomp ROADMAP #39)
- `GET /ffc/widget[?top=N]` (N 1..50, default 10): static HTML (inline script/style, no external JS/CSS/fonts) that reads
  `/api/ffc/online` + `/api/ffc/leaderboard` from the same host every 60 s; names via textContent only. CSP
  `connect-src 'self'`, `frame-ancestors *`. Embed: `<iframe src="https://SERVER/ffc/widget?top=5" width="320" height="360" style="border:0"></iframe>`.

## Bonus Data messages (ffc-decomp ROADMAP #96, #38)
- `GET /api/ffc/admin/bonus` lists dlc/VDEE messages; `POST {"secret","id","text"}` writes one (id 1..64,
  printable ASCII + newlines, <= 1023 chars, atomic), `POST {"secret","id","delete":true}` removes it. Served by the
  existing Nd count/list/contents. Each id reaches a save ONCE (the game flags it), so every announcement needs a new
  id; ids 1..7 also give fossil rocks 600..606 (empty in the USA ROM), ids 8..64 rock id 0 (verify in game first).
- s103 #76 news: ids 65..96 = NEWS (admin, same API): a stock game skips them; a game running the modded package
  (ffc-decomp docs/online/NEWS.md, 2 ov007 sites) shows them on EVERY Bonus Data visit, no flag, no rock.
- Generated per console (nas/dls_news.go + api/ffc_news.go; Nd `userid` -> the console's oldest VDEE profile, #53
  links): `97` your ranked row (current season of seasons.tsv, else all time: rank, Elo, W/L/D), `98` top 5 (>= 5
  matches), `99` active challenges.json entries with your progress. Listed FIRST (the game reads <= 64 entries); the
  text is cached 60 s per console so list size == contents length. A file named 97..99 on disk is hidden.
- s104 #77 mail inbox: up to 16 messages per player (main profile, #53 links), dlc/mail/VDEE/<pid>/<slot>, served
  to that player's console only as files `165`..`180` (the game keeps id % 100 = 65..80: shown on every visit with the
  modded package, skipped by a stock game), body `MAIL i/n` + text. Admin: `GET /api/ffc/admin/mail?pid=P`;
  `POST {"secret","pid","text"[,"slot"]}` (slot 0 = first free), `{"secret","pid","slot","delete":true}`,
  `{"secret","pid","clear":true}`. Any alias pid resolves to the main one.
- s105 #42 text replay: generated news file `196` (the game shows it as id 96, like mail) = the player's last 3
  confirmed matches (any queue): result, opponent, both teams by vivosaur name. Names from optional `vivos.json` next
  to the server (ffc-decomp `tools/online_news.py vivos --rom ROM -o vivos.json`), else `#id`.
- s105 #54 login MOTD: one admin text (<= 360 printable ASCII chars, ~10 rows x 36), dlc/VDEE.motd (outside dlc/VDEE/,
  never a Bonus Data file), served by the Nd action `motd` (empty body = none). The modded loader shows it in an OK box
  at the Wi-Fi top menu once per Wi-Fi connection and again when it changes; stock games and the vanilla ROM never ask.
  Admin: `GET /api/ffc/admin/motd`; `POST {"secret","text"}`; `POST {"secret","delete":true}`.

## Ranked vs casual (ffc-decomp ROADMAP #35, server-only)
- Each result row gets `queue` from the QR2 group holding both players at report time: Battle with Anyone (dwc_mtype
  0/1, "anybody") = `ranked`, friend battle (2/3, "private") = `casual`, no shared group = `` (counted as ranked).
- Every public `/api/ffc/*` stats read takes `mode=ranked` (default: all but friend battles) | `casual` | `all`
  (independent of `queue=modded|vanilla`). Rows from before the column count as ranked.

## Event / boss Plaza teams (ffc-decomp ROADMAP #40)
- Table `ffc_plaza_events` (record_id, name, start_at, end_at UTC; created on start + schema.sql). A dental2ds
  `tbl_main_na` record with any window is served to the game (search / random / specific, all via GetSakeRecords)
  ONLY while one window is open; records without a window are unchanged. Delete its last window -> always-on again.
- Make the team with decomp `tools/online_ghost.py` (owner 999000001; "boss" = whatever stats/moves you set), then
  `POST /api/ffc/admin/events {"secret","record_id","name","start","end"}` (RFC 3339, end > start; 404 unknown record),
  `POST {"secret","id","delete":true}`, `GET [?all=1]` (windows not over / all, `active`, `team_name`).
  Decomp `tools/online_ghost.py event ...` wraps the same rows over psql.

## Plaza team / ghost ratings (ffc-decomp ROADMAP #57)
- `GET /api/ffc/plaza[?sort=rating|ratings|wins&min=N&ghosts=1&limit=N]` (public, rate-limited): teams visible now,
  `ratings` count + `avg_rating` (game RateRecord, one per rater), self-reported `battle_win/lose/draw`, `ghost`.
- `GET /api/ffc/admin/ratings?record_id=N`: every rater pid + rating, histogram, average.

## Plaza ghost badges (ffc-decomp ROADMAP #78, server-only, s104)
- Another player's Team Plaza record is served with a badge prefix on `team_name` (cut to 12 chars): `#1`..`#3` = top 3
  of the ranked leaderboard (current season, >= 5 confirmed matches), or an admin badge from optional `badges.json`
  next to the server (`{"<pid>": "CHAMP"}`, 1..5 printable ASCII, wins over the rank). Main profile (#53 links).
  The requester's OWN records are never badged (the game must not upload a badge back). Recomputed every 60 s.

## Persistent player identity (ffc-decomp ROADMAP #53)
- A player is a profile id, bound to (WFC user id of the console firmware, gsbrcd = game code + a random code the
  save's Wi-Fi user data gets on its first connection). Same console + same save = same profile; a new save, a save
  moved to another DS (the game asks to "Update Wi-Fi User Information") or a new emulator firmware = a new profile
  (melonDS-verified, decomp docs/sessions/s100-online/identity.md).
- `GET /api/ffc/admin/links`; `POST /api/ffc/admin/links {"secret","alias","canonical","note"}` links an
  extra profile to the main one (one level: linking to an alias uses its canonical; old links follow);
  `{"secret","alias","delete":true}` unlinks. Table `ffc_player_links`.
- Every public `/api/ffc/*` stat (leaderboard, Elo, h2h, matches `pid=`) counts an alias as its canonical; a
  match between two linked profiles is dropped from the stats. `match_results` rows are never rewritten.

## In-game leaderboard name (ffc-decomp ROADMAP #52, s113)
- The modded ROM asks Nd action `lbname` after the modes; on "no name yet" it opens the game's own name keyboard once,
  then sends the text. The name (1..16 characters, `profanity.txt` words refused) is stored per profile
  (`ffc_lb_names`, all FFC profiles of the console's user id; a later new save on that console gets it too).
- Every `/api/ffc/*` stats view, the in-game news and `/ffc/widget` show it instead of the save's player name.
- Moderation: `GET /api/ffc/admin/names` lists them; `POST /api/ffc/admin/names {"secret","pid"}` deletes one
  (the game asks that player again on its next Wi-Fi visit).

## Tournaments + rewards feed (ffc-decomp ROADMAP #45, #43, server part)
- `tournaments.json` in the server working dir (example `tournaments.example.json`): single-elimination brackets,
  `players` in seed order (pairs 1-2, 3-4, ... in round 1; padded with byes), `start`/`end` UTC, `mode` casual
  (default: friend battles) | ranked | all. Edit the file to add a tournament; no restart needed.
- `/api/ffc/tournaments` (`?id=X`): each bracket resolved from **confirmed** match_results: a pairing is won by the
  first confirmed non-draw match between its two players inside the window and after both players' previous bracket
  win. Rounds, winners, the deciding match id/time, `champion`, `finished`. Profiles are canonical (#53 links).
- `/api/ffc/rewards`: champions of finished tournaments + top 3 by Elo (>= 5 confirmed ranked games) of every finished
  season. For a Discord bot to assign roles (#43); the bot itself (and its token) lives outside this server.

## Matchmaking tuning (ffc-decomp ROADMAP #34, server-only)
- Battle with Anyone (`dwc_mtype = 0` server-browser queries, package `ffcmatch`): the client already reserves the
  host with the closest QR2 `Rank` (its best saved team); the server narrows WHICH hosts it lists while you search:
  Rank within `rank_window` + `rank_widen_per_sec` x seconds, same region letter of the game code (VDEE/VDEP/VDEJ)
  for `region_sec`, not your last opponent for `rematch_sec`; everything off after `open_after_sec` (default 60 s).
  A pause > 30 s between queries starts a new search. Friend battles and self lookups untouched.
  `widen_hoststate` (default false = stock; suggested true): the first query's `dwc_hoststate = 2` also lists players
  still waiting (hoststate 0), so a joiner finds them on its first query instead of the second (~4 s later).
  `hold_empty_ms` (default 0 = stock; suggested 8000, max 20000): an empty answer is held until a compatible host registers
  (re-checked every 250 ms), instead of the client asking again 4 s / 12 s later; two held searchers are never
  given each other in the same instant (3 s pair guard). Log: `FFC hold: <pid> answered after ...` / `still empty`.
  The pair guard also applies to answers that are not held (any Battle with Anyone answer while `hold_empty_ms` > 0):
  once A was listed B, B's answers skip A for 3 s. `hold_empty_ms` 0 = no guard.
  A held answer waits in its own goroutine: the player's server-browser connection keeps being read, and any later
  request on it first releases the held answer (sent before the new request is handled; also for requests pipelined
  in one TCP read; the new request waits up to 6 s for it, longer than the 5 s write timeout, so order holds even
  when writes stall). A searcher is released at once, on all its server-browser connections, when the server relays
  a RESERVATION / RESV_OK to or from it, or its QR2 session shows it hosting (host state
  other than 0/2, or full). Log: `FFC hold: <pid> released after N (<reason>)`.
  `hold_max_concurrent` (default 64; missing or <= 0 = 64): beyond that many held answers at once, an empty answer
  is sent at once (stock); log `FFC hold: <pid> not held`.
  A backend reload/shutdown releases every hold (held answers and held friend RESERVATIONs) before the frontend
  waits for in-flight requests (package `ffchold`, RPC `RPCPacket.ReleaseHolds`), so a reload never waits for a cap.
- Friend match (dental2ds only; each key default 0 = off = stock, independent of `enabled`):
  `self_lookup_wait_ms` (suggested 150, max 1000): a `dwc_pid = X` lookup that finds nothing re-checks for up to this
  long instead of answering empty (an empty answer costs the DS 12 s).
  `self_lookup_auth_wait_ms` (suggested 1000, max 2000): the host's own lookup (caller public IP = entry) is answered
  only once its QR2 session has answered the QR2 challenge, so the DS knows its public address and recognises its
  entry (otherwise it re-asks 4 s later and every guest RESERVATION meanwhile gets RESV_WAIT, ~12 s lost). Only an
  answer sent after the challenge counts as the host's self-lookup. Log: `Self lookup <pid> answered after the QR2
  challenge, N` / `... before the QR2 challenge after N`.
  `friend_resv_hold_ms` (suggested 2000, clamped to 2000 so hold + RTT stays under the guest's 3 s resend): a guest's
  RESERVATION is held until the host's own lookup has been answered (+100 ms so the DS has handled it).
  **Requires `self_lookup_auth_wait_ms` > 0: turn that key on first, never `friend_resv_hold_ms` alone.** Without
  it the host's lookup is usually answered before the QR2 challenge and never counts, so every RESERVATION is held
  to the full cap (2 s added to every friend match). The hold ends as soon as the host has no QR2
  session. A lookup counts as the host's own only when the caller's public IP belongs to the host and to no other
  logged-in profile; guests sharing the host's public IP are never held.
  With every friend-match key off the lookup is the stock single pass; other games always are.
- Same-home NATNEG (error 80430/86420 between two consoles on one home network; `natneg/same_home.go`; both keys
  default off, independent of `enabled`): a pair is a candidate when both consoles share the public IP, both reported
  a private (RFC 1918) address with a port in the same /24 (not 10.0.2.0/24, emulator slirp), the two private IPs
  differ, and both profiles have a QR2 session. The /24 check guards against carrier NAT, but cannot rule it out.
  `natneg_same_home_shadow`: changes nothing; logs `NATNEG same-home candidate: would use local pair <a:b> first
  <bool> subnet <a.b.c.0/24>` and, once both report, `NATNEG same-home candidate outcome: public attempt
  succeeded|failed result <n>`. `first false` = the same pair negotiated again within 24 h (a game retry).
  `natneg_same_home_local`: per pair of profiles (any cookie): no state = local; a local success keeps the pair on
  local; a local failure, or a local attempt that never reports, puts it on public for 24 h (in memory; a restart
  forgets). Logs `NATNEG same-home: using local addresses ...` / `... using public ...` and
  `NATNEG same-home outcome: local attempt|public retry succeeded|failed`. Wins over shadow when both are on.
  Decomp: the game pings whatever address CONNECT carries (ffc-decomp `ProcessConnectPacket.c`); a ping timeout is
  not retried inside the negotiation (`DWCi_NNCompletedCallback.c`). Whether a new negotiation follows depends on
  the match type (`DWCi_ProcessNNFailure.c`) and is not yet settled per FFC mode: check shadow logs before
  enabling local.
- Settings: built-in defaults (`ffc_match.example.json`); copy to `ffc_match.json` in the server working dir to change
  them (re-read within 5 s of a change; `"enabled": false` = stock rank/region/rematch behaviour). A file with a
  mistake is not used: the previous settings stay and one `FFCMATCH` error line says why.
  `rematch_memory_sec` (600) = how long a match counts as "last"; `default_rank` (10) = a host without a Rank key.
  `widen_hoststate`, `hold_empty_ms` and the friend-match keys are switched only by their own keys, independent of `enabled`: a missing key
  (or no ffc_match.json at all) = off, so deploying a new build never turns them on by itself.
  Deleting the file while the server runs does not bring the defaults back: the settings read last stay until a restart.

## Cross-region relay
The server can stand between the two consoles of a match (`relay/`): each console connects to the relay instead of the
other one, and the team data that differs between the US and JP games is converted (`relay/xplay`). No console is patched.
- To turn it on: open the UDP port in the firewall, set `relay_listen_addr` (e.g. `:27903`) and
  `relay_public_endpoint` (the public IPv4 address and port, no host name) in `ffc_match.json`, restart once. The log says
  `cross-region relay listening`. The keys below are then read live.
- `relay_cross_region` (false): the master switch; US-JP matches go through the relay.
- `relay_all` (false): same-region matches too, so every battle is recorded; `relay_all_percent` (0 or 100 = all): the
  share of those that relays, the rest play direct.
- `relay_test_profiles` ([]): when not empty, only matches where both profile ids are listed relay.
- `relay_fallback`: see "Relay message checks".

## Battle bot (batch 83 proof of concept, batch 84 AI; off by default)
A player adds a bot profile's friend code and hosts a friend battle, or (batch 84, optional) searches in Battle with
Anyone; the server plays the other console through the relay as the GUEST. Package `battlebot` (bookkeeping, team
pool, AI processes), `gpcm/battlebot.go` (friend, status, RESERVATION over GP, RESV_OK), `qr2/battlebot.go` (reserved
search ID, NATNEG cookie push), `qr2/battlebot_anyone.go` (Battle with Anyone), `natneg/battlebot.go` (CONNECT to the
relay), `relay/bot.go` + `relay/bot_ai.go` (the bot itself, side 1). Everything sent to a console is standard protocol.
- Keys (ffc_match.json, read live): `battle_bot` (false), `battle_bot_profiles` ([]; only ids 999000000..999099999
  count, a range no player can hold; one is enough), `battle_bot_max` (3: bot matches AND AI processes at once),
  `battle_bot_join_delay_ms` (2000), `battle_bot_battles` (3: then the bot answers "quit"),
  `battle_bot_minutes` (0; batch 188: past that number it still agrees to a rematch while the session is younger than this and a seat is
  free, at most 60), `battle_bot_pause_ms` (1800, batch 188: the wait before each of its commands, 500 to 5000), `battle_bot_level`
  ("hard"; easy | normal | hard, "boss" = hard), `battle_bot_name` ("FFC Bot", ASCII, max 8), `battle_bot_sim`
  (/opt/ffc-replay/ffc_replay117; 1.15 is the oldest that should run: 1.11 to 1.14 drop a rotation with an attack), `battle_bot_pack` (/opt/ffc-replay/ffc_replay_usa.pack2), `battle_bot_teams`
  ([/opt/ffc-replay/repo/replay/tournament_teams_150.json]), `battle_bot_team_lists` ([] = every list),
  `battle_bot_decision_ms` (8000; the AI is told to answer in 5/8 of it, or in 2 s while several bot matches run), `battle_bot_mem_mb` (512, RLIMIT_AS per AI process; -1 = none),
  `battle_bot_anyone` (false), `battle_bot_anyone_wait_ms` (0), `battle_bot_hosts` ([] = everyone; else only these host
  profile ids), `battle_bot_anyone_top` (0 = Battle with Anyone uses every pool team; N = the N strongest), `battle_bot_counterpick`
  (the trio model for friend battles; "off" = the pool team's own three), `battle_bot_counterpick_mix` (false),
  `battle_bot_counterpick_worst` (false; true = only the worst case counts, not that people often field their first three),
  `battle_bot_max_rounds` (50; -1 = no limit). Needs the relay running (`relay_listen_addr`,
  `relay_public_endpoint`). It plays both versions of the game (the relay converts its messages for a Japanese console);
  `battle_bot_us_only` = only the US one. It keeps the tournament's confusion clause (one confused opponent at a time, no
  infection; `battlebot/clause.go`) unless `battle_bot_confusion_clause_off`. It never boosts a
  vivosaur that poison may take before its next turn.
- AI (batch 84): one `ffc_replay` serve-mode process per bot match (FFC_SERVE=1, JSON lines; decomp replay/BOT.md),
  started when the host's NATNEG reaches the relay and killed when the session ends; nice 19, own process group,
  RLIMIT_AS, own TMPDIR. Every setup/battle message of both sides goes in (`msg`), the bot asks `choose` after the
  setups and on each of its turns and sends exactly the returned bytes (0x100c9 + 0x100d7 = two commands, one per
  0x100b9). The keepalive runs on its own while the AI thinks. AI start failure, death, an answer slower than
  battle_bot_decision_ms, an unexpected answer, a turn disagreement with the console, or a bot turn stalled 45 s ->
  0x100e5 give-up (or a GT2 Close in the lobby) and the session ends. First (batch 158), once in a match, a
  process that died, hung or answered nonsense is replaced: the new one gets the battle's messages and the battle goes on. A host that does nothing for 15 minutes, in a
  battle or outside one, or whose setup stays incomplete for 20 s, is disconnected.
- A move the confusion clause or the wasted-move check rules out is replaced by the first allowed one of: a weaker
  level's attack, another attack from the list (not for a wasted move), a weaker level's rotation or end turn, end turn.
- Friend battles, which team (batch 155): with `battle_bot_remember_days` (0 = off) the bot draws from the 10 pool rosters that do best
  against the five this player showed in their last friend battle, if that was at most so many days ago; none twice before all 10
  were used. `battle_bot_strong_teams` (""; ffc-assets `replay/bot_sets5.json`, lists "boss" and "daily") = when that five had two or
  more S or A tier vivosaurs, from the 10 best of these sets instead. The first battle with a player and Battle with Anyone go
  through all teams as before; the preview of the coming battle is never used for this. With `battle_bot_tier_teams` on no five
  is kept (batch 207), and those in the file go at the next start or within an hour: only the tier, the levels and the date stay. The fives are in
  `state/bot_last_fives.json` (profile id, row numbers, date; private). To forget a player (a deletion request), stop the server
  and remove the entry; with `battle_bot_remember_days` at 0 the file is deleted within an
  hour (not when the settings file could not be read). Entries older than the setting go every hour. Another
  `battle_bot_strong_teams` counts for a player from their next preview on. The privacy page says 30 days: change both together.
- Teams by tier (batch 184): `battle_bot_tier_teams` (""; ffc-assets `replay/bot_sets5.json`, lists "limit_F" to "limit_S+") = the bot
  brings a team of the tier the player used last, in friend battles and Battle with Anyone. A team's tier is that of its highest-tier
  vivosaur (the mods' list, `battlebot/tiers.go`: change it there when the mods change theirs). A player the bot has not seen (or not for
  `battle_bot_remember_days`) gets B tier teams in Battle with Anyone and the whole pool in a friend battle. Since batch 190 that is only
  the team it has ready: the console shows its five first, and when they are of another tier the bot brings a team of theirs in that same
  battle (by the tier alone, not by the vivosaurs). From Battle with Anyone only the tier is kept, in the same file. Read
  live; it goes before `battle_bot_strong_teams`. The privacy page describes it.
- A random team, the best three in front (batch 205): with `battle_bot_tier_teams` the bot draws from all teams of the player's tier and level in
  friend battles too, no longer from the 10 best against the player's last five; none twice before all were used (by anybody). Of that
  team it fields the three that do best against the five the player has just shown, the best starter in the attack zone
  (`battlebot/front.go`, `placement.json`). In Battle with Anyone, where both sides field the first three they show, it now answers the
  player's first three; before, each team had its usual three. On the ladder's levels 1 to 9 it does so in 0, 10, ... 80 % of its
  battles and fields the team's usual three in the others. With the F teams of ffc-assets that keeps the steps between the levels even
  (simulated: 55 to 63 % against the level below over all tiers, 50 to 65 % in F; with `ladder_ai`, batch 208: 55 to 61 % and 51 to 65 %).
- `battle_bot_avoid` (batch 160; [] = none): species (row numbers) that cost a three 20 points in the friend-battle pick and in the
  choice among remembered players' rosters. For species the bot does much worse with than the model says. Battle with Anyone keeps
  each roster's own three. A change counts for a remembered player from their next preview on.
- `battle_bot_same_vivosaur_max` (batch 194; since batch 205 0 or below = no limit, the default; an older server needs -1 for that): the bot fields a vivosaur against the same player at most this many
  battles in a row, over friend battles, rematches and Battle with Anyone. At the limit it rests for one battle: the bot takes a team
  with three others and picks from them (`battlebot/repeat.go`). A team file with too few others lets the fewest play once more.
  Kept in memory only, for 7 days: a restart forgets it. The log says "resting" with a friend battle's pick.
- `battle_bot_seer_hosts` (batch 200, a test; [] = nobody, read live): only against these host profile ids the bot is the "seer"
  (`battlebot/seer.go`): it knows the battle's coming random numbers and is named "Seer Bot" in the battle. Since batch 208 it brings,
  of the full-strength teams of the player's tier, the one that does best against the five the player has just shown (simulated: 97 %
  against level 20, 86 % in F); without `battle_bot_tier_teams` or the pick model always the same S+ team. Not a fair opponent, so never for everybody: `battle_bot_level` does not take "seer". Needs ffc_replay 1.22 (an older one plays
  "hard" instead, with a warning at each move). Records say `battle_bot_level: seer`: leave them out of win rates. A match that has
  started keeps its level. Never put a player's id into this public repository.
- `battle_bot_ladder` (batch 203; false, read live): the bot has 20 levels and follows the player (`battlebot/ladder.go`): one up after three
  wins in a row against it, one down after three losses in a row (`battle_bot_ladder_row`, 0 = 3; then the count starts again), over friend battles and Battle with Anyone. It
  changes within a connection too: a rematch has the new level and name. Level 1 is the game's own AI, 20 is "hard";
  the steps between are about even (each level wins about 57 % against the one below, ffc_replay 1.23 `replay/BOT.md`). The level is AI
  strength only: teams still go by the player's tier. It goes before `battle_bot_level`, the seer's players keep the seer. A player without
  a level starts at `battle_bot_ladder_start` (0 = 10). A player who leaves or goes
  silent in the middle of a battle has lost it. A draw and a battle the bot ended for a fault move nothing.
  The bot's name is the level's: "Bot Lv1" to "Bot Lv20", in the friend list too, `battle_bot_ladder_names` = 20 others (ASCII, 8 characters at
  most); the Japanese game holds 4 characters: "Lv1" to "Lv20". `battle_bot_ladder_hosts` ([] = everybody): only these profile ids, for a
  test. The level is kept in `state/bot_last_fives.json` and goes after `battle_bot_remember_days` without a battle; that setting at 0 = no
  ladder. While it is on the privacy page says so, with a version of its own. An ffc_replay before 1.23 plays "hard" instead (level 1:
  "easy"), with a warning at each move: update it first. Records: `battle_bot_levels`, one per battle; count win rates per level.
- `ladder_ai` in the file of `battle_bot_tier_teams` (batch 208): how the AI plays at levels 1 to 20 in each tier, as policies of ffc_replay
  (`"policy"` of `choose`), in place of its own "l1" to "l20". Teams and picks get stronger with the level too, in some tiers faster than in
  others; these settings make up for it, so that each level beats the one below about as often. Without the key, or for a tier that
  is not in it, the levels are as before. No new ffc_replay is needed.
- `battle_bot_ladder_tiers` (batch 204; false, read live): with the ladder, a player has a level for each tier they play. The console shows its
  five before the bot has to, so the bot takes the level, the name and a team of that tier then: "S+ Lv12", "S+12" in the Japanese game. In
  the friend list it has its usual name (`battle_bot_name`): the tier is not known there yet. A tier without a level starts at the one
  the player had before this was on, else at `battle_bot_ladder_start`. Switched off, the one level for all tiers is as it was.
- Weaker teams for the lower levels (batch 204): the file of `battle_bot_tier_teams` may have lists `ladder_F` to `ladder_S+`, each team with
  `"levels": [from, to]`. A player on the ladder meets those whose levels hold theirs; above them (17 to 20 in ffc-assets
  `replay/bot_sets5_tiers.json`), and with a file without such lists, the tier's `limit_` teams as before.
- Attack rules (batch 155, a trial): in `battle_bot_attack_rules_pct` percent of its battles (0 = none, the default; read live
  at the start of a battle) a status move without damage (poison moves excepted) gives way to a damaging attack while two or more
  opponents are left, and when the AI ends a turn in which the bot has not attacked, the normal level's attack is played instead,
  if it has one. The relay record says which battles had them (`battle_bot_attack_rules`, one per battle).
- Rank: the bot's 0x100ba has the rank from the host's (the lower of both players', at most 20), so both get the same FP.
- The AI as its own service (batch 159, optional): install `deploy/ffc-bot-ai.socket`, `ffc-bot-ai@.service` and `ffc-bot-ai.slice`,
  and `deploy/ffc_bot_ai.py` in /opt/ffc-replay (adjust the file names in the service; an AI upgrade changes them too), `systemctl enable --now ffc-bot-ai.socket`, then set `battle_bot_ai_socket` to
  `/run/ffc-bot-ai.sock` (read live; "" = the server starts the AI itself). One process per connection; it ends with the
  connection, also when it hangs (ffc_bot_ai.py, 2 s). Limits and priority come from the units, not from `battle_bot_mem_mb`. `battle_bot_sim` and `battle_bot_pack` must
  still name existing files, and the service must run the same ones. Not reachable = the self-test fails and the bot takes no
  reservations.
- Team: every battle, a rematch too, brings another pool entry; none comes twice before all have been used (kept
  over restarts in `state/bot_used_teams.json`; delete it to start over). `team` builds the bot's 0x100ba + 3x 0x100d1 (fielded `rows`/`kaseki`, the bot's name, a fresh seed per battle); the
  lobby 0x100b4 is the AI's own (batch 86) with the bot's name, (1,row) x5 at +0xd4 and the five 0x100d1 records at +0xf8:
  the fielded three first, then the roster's other two (`roster_rows`), or two borrowed from other pool teams. The
  vivosaurs carry names of characters from the game, drawn anew for every battle (batch 189, `relay/bot_names.go`;
  `battle_bot_nicknames` and `battle_bot_nicknames_jp` = other lists, read live) and random colours (batch 191, off with
  `battle_bot_plain_colours`): the recipe word at +0x10 of 0x100d1, the first of each lobby record.
- Friend battles: GP status 6 (hosting) with a bot friend -> after the delay, the bot joins; a (human) mutual
  friend who is online gets 30 s to join first ("waiting to join: mutual friend N is online ..."). It never joins a room
  that has somebody in it. It looks every second for up to 10 minutes while the host keeps hosting (an old match with
  that host still open, 5 s after the last one, every seat taken) and tries again after a round without a connection (refused, silent or failed; at most 5). The bot sends RESERVATION v90 (type 3,
  friend) every 3 s -> RESV_OK -> NATNEG cookie -> CONNECT to the relay -> GT2 -> the game.
- Battle with Anyone (`battle_bot_anyone`): when a searcher's own server-browser query finds no host at all, no
  other searcher session exists, and it has searched `battle_bot_anyone_wait_ms`, the server sends it a RESERVATION
  in the first bot id's name as a QR2 client message (match type 0 = the host's dwc_mtype, from the bot's reserved
  search ID), resent every 3 s; the host's RESV_OK to that search ID comes back through SendClientMessage -> NATNEG
  cookie -> relay, as above. While on, real Anyone guests' RESERVATION fields are logged ("RESERVATION fields (QR2)").
- Never ranked: no QR2 group, no `ffc_battles` row, a result naming a bot is refused (`nas/dls_result.go`); the relay
  record says `battle_bot`, `ranked: false`, `battle_bot_level`, `battle_bot_team` (file/list/position),
  `battle_bot_end` (why the bot's side ended), `battle_bot_ai` (decisions, median and longest time, moves the server replaced),
  `battle_bot_mode`, `battle_bot_rows`, `battle_bot_lobby`, `battle_bot_roster` (no names).
- Log lines: `BATTLEBOT` (seat taken / ended and why, team pool size), `RESERVATION ... (battle bot)` /
  `(battle bot, anyone)`, `Battle bot ... joins Battle with Anyone searcher`, `battle bot ... (friend|anyone, level,
  team) expects host`, `battle bot ... ending the session: AI: ...`, `battle bot AI stopped after N decisions`.


## Replay videos (batch 178; off by default)

A player picks one of their last online battles with `/video` in Discord and gets a link. A video of the battle in the real game appears
there later, stays for a while and is deleted. This server only keeps the queue and the files; the video is made on another machine.

How a video comes to be:
1. `/video` (ffcbot, `replay_videos` in its own config) lists the last 10 battles of the player's linked profiles and asks for one. Only the
   two players of a battle can. The same battle asked twice is the same video. The link works at once and says how far it is.
2. The operator looks for work: `./wwfc replay-videos list` in the server's directory, as its user (no output = nothing to do). It prints no
   link and no player.
3. `./wwfc replay-videos take JOB` starts one: record file, battle number and a one-time code for the uploads of this job. The code works
   until the job is done or `replay_video_lease_hours` are over; then the job goes back to the queue (three times, then it failed).
   `take -again JOB` makes a new code (the old one and what it uploaded are gone), `give-up JOB WHY` ends a job.
4. The machine that made the videos uploads them (without and with the time to think; one of them is enough) and says "done".

Uploads, plain http: `GET /api/ffc/video-upload/JOB` says what has arrived; `PUT /api/ffc/video-upload/JOB/VERSION?at=N&size=N&sha256=H` sends
the next piece (up to 8 MB; VERSION = `nogaps` or `gaps`; `at` has to be what has arrived, 0 = from the start); `POST .../done`, `/beat`
(more time), `/fail {"why"}`. The code is never sent: every request is signed with it (HMAC-SHA256 over method, path and query, time, nonce
and the SHA-256 of the body; replayvideo/sign.go), a request works once and for two minutes, and the answers are signed too. A file is
checked as a whole (SHA-256, complete MP4) before it counts, and nobody sees anything before "done".

Keys (ffc_match.json, read live):

| Key | Default | |
|---|---|---|
| `replay_videos` | false | off: every page and route answers 404 |
| `replay_video_jp` | false | also battles with a player on the Japanese version |
| `replay_video_per_day` | 3 | new videos in a server day (6 AM in New York), all players together |
| `replay_video_per_player` | 2 | new videos for one player in 24 hours |
| `replay_video_waiting` | 10 | videos that are not ready yet, all players together |
| `replay_video_lease_hours` | 3 | a job without news for this long goes back to the queue |
| `replay_video_hours` | 72 | how long a video is kept |
| `replay_video_max_mb` | 1500 | all videos together; the oldest go first |
| `replay_video_file_mb` | 120 | one file |
| `replay_video_downloads`, `replay_video_downloads_each` | 8, 4 | downloads at the same time, all and for one address |
| `replay_video_kb_per_sec` | 3000 | speed of all downloads together |

- Files and queue: `state/replay-videos/` (`queue.json`, `<job>-<version>.mp4`, `.part` while it arrives). Only files with these names are
  deleted, at start and every 3 minutes, also while the feature is off. An upload is refused when the disk would have less than 2 GB left.
- The queue has the Discord account of who asked and when; it is forgotten about 2 days after the video is gone.
- /ffc/privacy speaks about the videos only while `replay_videos` is true. The policy promises to announce such a change first, so
  announce it, give the page a new version and date, and then turn it on.
- The video shows side 0's view of the battle; the page says whose side that is.

## Play in the browser (batch 173, first stage; off by default)
A person on the page `/ffc/play?key=...` plays the server's seat of a friend battle against a player on a DS. The console side is the
battle bot's; the simulator is the referee: it says whose turn it is and which moves there are, and the person picks one of those
(`battlebot/browser.go`, `relay/bot_person.go`, `api/ffc_play.go`, `api/ffc_play_page.go`). Nothing a browser sends reaches a console.
- Keys (ffc_match.json, read live): `browser_play` (false), `browser_play_profiles` ([]; one room each, ids 999000000..999099999 that are
  not in `battle_bot_profiles`), `browser_play_key` (""; 16 or more random letters and digits). Without the switch, a usable profile or the
  right key the page and its API answer 404. It needs what the battle bot needs (relay, AI, team pool), but not `battle_bot` itself.
- To play: open the page with the key, choose a name and a team. The page shows the room's friend code. The DS player adds it, connects
  (the friend is online while somebody holds the room) and hosts a friend battle. Another friend who is online has 30 s to join first.
- One person holds a room; leaving, or two minutes without a request, frees it. The seats count together with the battle bot's
  (`battle_bot_max`); with none free, or under 90 MB of free memory, the page says busy.
- 60 s for each choice, then the AI (level normal) makes it and the page says so; the third time in a row the seat gives up, as it does when
  the page is gone. The console's three are shown only after the person's own three are fixed. A rotation is offered only while an attack can be
  paid after it. The battle bot's own rules (confusion clause, wasted moves) are not applied to a person, as they are not to a player on a DS.
- Records go to `logs/relay-browser` (`browser_play`, `ranked: false`), not to `logs/relay`, so results, statistics and exports do not
  have them; they are deleted after 90 days too. The battle bot does not remember a team it met there.
- The names in `battlebot/browser_names.json` come from `ffcbot/data/vivo/vivosaur_stats.json`.

## Relay message checks (batch 92)

Every game message of a relayed match is checked against what a stock DS sends (`relay/msgcheck.go`).

- **Enforced:** the framing, and the sizes and fixed values of the messages the relay re-lays (`relay/xplay`). The match
  ends for both consoles with `end_reason` `invalid_message`. Unreliable packets other than DWC's match commands are
  dropped and the match goes on. Batch 93: DWC messages of kinds 1-4 only, within the DS's own sizes.
- Sent twice (batch 188, `relay_send_twice`, read live): "weak" = game messages to a console whose connection lost something in the last
  2 minutes go out again 60 ms later, "all" = to every console, "" = off (the default). Keepalives never. Counted as `sent_twice` in the
  record, not in `retransmits`.
- A player who left (batch 187, `relay/left.go`; `relay_left_off` = off, read live): when a player's login connection closed and the
  console fell silent with it, for 3 s, the relay ends the match for the other one instead of letting it wait 20 s; `end_reason` `left`,
  `end_leg` = who left. Not when only one of the two signs is there, when both have gone, or against the bot.
- **Enforced since batch 121** (`relay_value_rules_off` = log only, read live): values the game doesn't have, such as a
  side, vivosaur, zone or skill number out of range (`valueRules`). The match ends in the same way.
  Batch 150: for both versions of the game, and also a message type, name, rank 0 or give-up the game doesn't send, and a
  move in the other side's turn.
- `nn_cookie_group_only` in ffc_match.json (batch 132, read live): how NATNEG cookies are matched to a match group.
- Other checks compare the messages with what the game sends: the first difference per rule, console and match is logged
  ("message check: ...") and all are counted in the record's `check_hits`.
- Before enforcing a rule, run it over fresh records:
  `FFC_RELAY_RECORDS=<dir of *.jsonl.gz> go test ./relay -run TestMessageChecksOnRecords -v`.
- `relay_fallback` (`ffc_match.json`, read live) sets when a pair whose relayed match
  failed may play direct: `off` (never; nothing pauses the relay either; in the example), `server` (only when the relay heard
  from neither console), `any` (any failure; without the setting).

## Challenges (ffc-decomp ROADMAP #73, server part)
- `challenges.json` next to the server (`challenges.example.json`; re-read per request): id, title, start/end (UTC),
  kind `games` | `wins` | `games_with` | `wins_with` (+ `creature` id), `target`, optional `queue` (ranked default,
  casual, all), `modded` (true/false), `reward` (text; admins hand rewards out).
- `GET /api/ffc/challenges` (public, rate limited): every challenge with `active`, `completed` and per-player
  `count`/`done`/`completed_at` from confirmed results (linked profiles = one player); `?id=`, `?pid=`, `?active=1`.
- In game: announce a challenge with a Bonus Data message (#96); an in-game challenge/news screen is a package item.

## Abuse limits (ffc-decomp ROADMAP #69, API part)
- Public `/api/ffc/*` reads: per client IP 20 requests burst, 60/min refill (HTTP 429 + Retry-After); loaded match
  rows cached 15 s per time window. Admin endpoints (secret) unlimited.
- Open connections (batch 103, package `connlimit`): 1024 per port and 64 per client address; over it a connection is closed at once.
- Game protocols (package `ffclimit`, per client IP token buckets; burst, refill/s): GPCM new connections 20, 1/3 s
  and login commands 20, 1/3 s (over: connection closed / login error); GPCM packets 200, 20/s; server browser 120,
  10/s (over: connection closed); QR2 UDP 600, 100/s and NATNEG UDP 400, 60/s (over: dropped); NAS HTTP 120, 10/s and
  SAKE HTTP 120, 10/s (over: 503). Sized for several consoles behind one home NAT (a two-console pair on one IP never
  comes close). Refusal counts: `limited` in `/api/ffc/admin/dashboard`; first refusal per IP+rule per minute logged.

## Banned-vivosaur lists (ffc-decomp ROADMAP #75, server part, s103)
- `banned.json` next to the server (example `banned.example.json`): `[{"id","queue":"ranked|casual|all","modded":null|true|false,
  "creatures":[ids],"start","end"}]` (<= 64 rules; start/end optional RFC 3339). A match where either team holds a
  banned creature (matching queue/modded/window) is left out of every public stat (leaderboard, Elo, challenges,
  rewards, news); re-read with the 15 s match cache. The game still lets the battle happen (client refusal = package work).
- `GET /api/ffc/banned` (public): the rules. `GET /api/ffc/admin/banned[?days=N]` (1..400, default 30):
  rules + violations `{match, rule, pids, creatures}` (the side(s) that broke it).

## Event packages / reskins (ffc-decomp ROADMAP #82, s106)
- `package/events.tsv` (copy `events.example.tsv`): `<event>\t<start>\t<end>` (RFC 3339 or YYYY-MM-DD UTC, end
  exclusive). While a window is open and `boot/<game>.<event>.bin` exists, the Nd `boot` action serves that manifest
  instead of `boot/<game>.bin` (nas/dls_event.go). First open window wins; no file = base. Players get it at the next
  Wi-Fi menu visit; stock games never ask. The older `package/*.bin` and `balance/*.bin` files are no longer read.
- Each event package = a FULL signed package (hack code + reskin) with a HIGHER counter than the base one; after the
  event re-sign the base package with a higher counter again (the loader refuses lower counters until a restart).

## Rule-set modes (ffc-decomp ROADMAP #44, s106)
- `package/modes.tsv` (copy `modes.example.tsv`): `<mode>\t<display>` (<= 4 lines, display <= 20 ASCII; `default` =
  the base manifest). Nd action `modes` returns the list; `boot` with the mode serves `boot/<game>.<mode>.bin`
  (see "Stage-0 packages"). The s106+ modded ROM asks "Play this
  battle with the rules: <display>?" per mode (current first) and re-fetches on a different pick; matchmaking splits
  modes by package/table crc. Each mode package: own counter sequence (the loader keeps one replay floor per mode).

## Stage-0 packages (ffc-decomp docs/online/STAGE0.md, s116 + s125)
- Run dir `boot/`: `VDEE.bin` (default manifest), `VDEE.<mode>.bin` (mode in `package/modes.tsv`), `parts/<hex16>.bin`
  (content-addressed, shared). Nd actions `boot` / `bootpart` serve them (nas/dls_boot.go).
- Upload (admin, apiSecret): `POST /api/ffc/admin/boot {"secret","mode","display","manifest":b64,"parts":[b64..],"force"}`;
  checks format/bounds + every part's length and SHA-512 against the manifest (never the signature: consoles do), writes
  parts first, manifest last (atomic renames); `display` adds/updates the modes.tsv row; counter <= installed refused
  unless `force`. `GET /api/ffc/admin/boot` lists manifests (counter, label, parts, missing, listed).
  Client: ffc-decomp `tools/online_upload.py`.
- Patch status (batch 12): every `boot` request with a valid SVCLOC token upserts `ffc_stage0_seen` (user_id, gamecd,
  first_seen_at, last_seen_at; last_seen_at moves at most hourly; no IP). Per profile: join `users` on user_id and
  `gsbrcd LIKE gamecd || '%'` (query in database/stage0_seen.go).

## Self-service restore: mod review of ambiguous attempts (batch 12)
- `/ffc/restore_fc` with more than one fresh profile under the typed name no longer dead-ends: the attempt is kept in
  `ffc_restore_requests` as a pending review (status `pending_review`, one row per candidate, `review_ref` = the R-code).
  The player gets the same `needs_admin` answer + R-code as before (nothing that says "ambiguous"); the page tells them
  to post the code in the Discord or ask a mod there. Same name + friend code (digits) = same R-code on every retry;
  a friend code failing the checksum for every candidate is `check_code`; at most 3 open reviews per name.
- Admin (apiSecret): `GET /api/ffc/admin/restore_fc/reviews[?limit=N]` (candidates' throwaway ids + profile creation
  time), `POST /api/ffc/admin/restore_fc/review {"secret","ref":"R-12","profile_id":N}` (same checks as a
  self-service restore; the chosen row becomes the `success` row that `restore_fc/undo` takes) or `{"dismiss":true}`.
  Events `ffc_self_restore_review`, `ffc_restore_review_closed`.
- Batch 13: each candidate in the list also has `ingame_name` (current; null = profile gone), `first_seen_day` /
  `last_seen_day` (server days with a `ffc_playtime_daily` row; null = none recorded), `has_played` (match_results:
  a pick would be refused as `candidate_has_played`) and `battle_sessions` (connected `ffc_battles`). Never an IP.
- Batch 13, Discord bot (bot key, loopback, same handlers and database calls as the admin routes, so the same checks
  and answers): `GET /api/ffc/bot/restore_reviews[?limit=N]`, `POST /api/ffc/bot/restore_review
  {"mod_id","ref","profile_id"}` or `{"mod_id","ref","dismiss":true}`, `POST /api/ffc/bot/restore_review/undo
  {"mod_id","ref"}` (undoes only the restore that review made, found by its R-code, and never with force: a restore
  with activity since still needs the admin undo with force). `mod_id` = the mod's Discord user id, required.
  Who acted is in the events: `by` = `admin` or `discord:<id>` on `ffc_restore_review_closed` and
  `ffc_self_restore_undo` (the bot's undo also carries `ref`). Bot commands: ffcbot/README.md "Restore reviews".

- A restore, its undo and the admin restore take the Discord link, playtime, leaderboard name, searches and network
  history along (batch 104). Battles and results stay with the id they were made with, and make an undo need `force`.

## Self-service restore: one per save, per-console speed limit (batch 24)
- Rules of `/ffc/restore_fc` now: the fresh profile (made in the last 24 h, no match played) is found by the exact
  in-game name; the friend code's checksum must fit its game; not in the reserved range, not in use, no leftover data;
  the old profile id must not already have a successful restore. **One restore per save**, a save being
  (NAS `user_id`, `gsbrcd`): a save with a successful, not-undone restore is not restored again, but another save on
  the same console is (was: one per console, which left a second save on one console on `no_matching_profile`).
- `ffc_restore_requests.new_gsbrcd` (new, idempotent migration at start): the save's gsbrcd. Old rows are backfilled
  from the users row on the same console at `new_profile_id` (rejected, pending, undone rows) or, for a standing
  success, at `old_profile_id`; a row neither finds keeps `''` and counts as that save only while the profile it
  restored still has the same gsbrcd. The unique index per console (`ffc_restore_requests_user_success_idx`) is
  dropped; `ffc_restore_requests_save_success_idx` is unique on (`new_user_id`, `new_gsbrcd`) for standing successes.
- Answer `already_restored_save` (category and reason, with an R-code): the only fresh profile under the typed name is
  a save that already has its old friend code. Page text: "This save already has its old friend code. If the game
  still shows error 60000, ask in our Discord with your R-code: R-n". Only ever about a profile matched by the name,
  never by the friend code, and names no profile, code or player. Counted under `needs_admin` in the restore funnel.
- **Speed limit**: a console completes at most `selfRestoreDeviceLimit` (default 3) self-service restores in any
  rolling `selfRestoreDeviceDays` (default 7) days (config.xml; absent or 0 or less = default). Undone restores count;
  a mod's review pick does not. A further *valid* attempt is not refused: it becomes a pending mod review (reason
  `device_limit`, one candidate) in the batch 12 flow, the player gets `needs_admin` + R-code, mods resolve it with
  `/restore` in the bot (or the admin review endpoint). The reviews lists now carry `reason` (`ambiguous_profile` or
  `device_limit`). The admin `/api/ffc/admin/restore_fc` stays unrestricted.

## Discord bot data: battles, playtime, account links (ops 2026-12-06, server part of ffcbot/)
- Off unless config.xml `<discordBot><enabled>true</enabled><apiKeyPath>/etc/ffc/bot-api-key</apiKeyPath></discordBot>`.
  Tables are created either way (`database/ffc_play.go`); package `ffcplay` records, the bot (ffcbot/) reads.
- Battles (`ffc_battles`): one row per RESV_OK pairing (any match type), written when it ends: `host_pid` = the side that
  answered RESV_OK, `guest_pid` = the side that sent RESERVATION, `mtype` (0/1 Anybody, 2/3 friends), NATNEG pair result,
  `connected` (result 1), `end_reason`: `left_match` (a player's GP status left 2/6, >= 10 s after NATNEG),
  `disconnect`, `natneg_failed`, `no_natneg` (no result within 60 s), `superseded` (a new reservation), `timeout` (3 h),
  `server_restart`. This table doesn't say who won: `ffc_battle_results` does.
- Batch 89 (bot overhaul phase 1, server data only): Battle with Anyone sessions get rows too (their RESV_OK goes over
  QR2, `qr2/ffc_anyone_battle.go`; before, only GP friend battles had rows): `mtype` 0 (`database.MTypeAnyone`, the
  reservation's DWC "anybody" type), same_console / same_network looked up from both GP sessions; battle bot ids never
  get a row. `GET battles` still serves friend battles only (Anyone rows are left out until the bot handles them).
  New nullable columns: `relay_state` (`relayed` | `fallback` | `not_selected` | `none`, natneg's decision in
  `relayEndpointFor`), `fallback_why` (fallback only: why the pair's earlier relayed attempt was marked direct),
  `natneg_cookie`, `record_file` (the relay record's file name under logs/relay, set when the relay writes it, by
  cookie). NULL = not known. Per-battle replay results: `ffc_battle_results` (one row per battle of a relay record,
  `UNIQUE (record_file, idx)`, `session_id` = the `ffc_battles` row with that record_file; end_type ko | giveup | quit |
  timeout | desync | incomplete; winner_pid, quit_pid, teams as vivosaur rows, kos/dmg [host, guest], flags), filled by
  `wwfc import-battle-results [-dir DIR] [FILE.summary.json ...]` from the replay job's summaries (idempotent; battle
  bot records skipped), served by `GET battle_results?after=SEQ&limit=N` (max 500; a changed row gets a new seq).
  Batch 198: the Discord bot decides Ranked matches with them, within seconds after the players left:
  - The job (`ffc-replay-results`, outside this repo) is started by a systemd path unit when a record appears; the 15 minute timer
    stays as the safety net. Results can so be there before their battle session is: the session's INSERT, or its record file, gives
    them the `session_id`, a new seq and a new `computed_at` (`linkBattleResults`), and the import looks the session up again itself.
  - `record_battles` = how many battles the record has (NULL = an older summary), so a reader knows when it has all of them. A session
    in which no battle started is one row with idx 0, `record_battles` 0 and flag `no_battle`.
  - A record's summary line has `vanished_pid`, the console that went silent (relay/record.go `vanished`). When the last battle ends with the
    recording and it is set, the battle is a `quit`: the other player won, `quit_pid` left. Not set = nobody can tell: `incomplete`.
  - A knockout has no winner when the simulator warned or failed. Flag `false_ko`: the consoles went on after the simulator's
    knockout, and the give-up or the vanished console decided the battle. Flag `give_up_unclear`: not exactly one give-up message, or not from the side that lost.
  - `GET battles` has `no_record` true for a session that wasn't relayed: there will be no result.
- Playtime (`ffc_playtime_daily`, per profile per SERVER day: starts at `<discordBot><dayResetHour>` (default 6):00 in
  `<dayResetZone>` (default America/New_York, follows daylight saving); rows written before 2026-12-07 are UTC days
  and stay as they are): in a match (status 2/6) counted up to 2 h per unbroken stretch (owner 2026-12-09: rematches inside a session send no status; the cap stops a console left in a finished battle from earning),
  searching (3) up to 10 min, menu only 3 min after the player's last non-keep-alive command; a 15 min gap or the
  connection closing ends a stretch. Batch 37: a 15 min gap inside a match (2/6) is counted (a console in a battle
  sends only keep-alives, which before batch 37 never reached the tracker, so battle time was lost); the 2 h cap
  still bounds it, and a dead console is cut when the frontend reaps its silent connection (15 min). Credited to the server day each part of an interval falls in (an interval that crosses the reset is split);
  the bot API's `today` / `last_7_days` totals are server days too; flushed every minute.
- Links (`ffc_discord_links`, one Discord account -> many profiles, one account per profile): the bot asks for a
  challenge with the player's friend code; the server checks the code's checksum against that profile, refuses a
  profile linked to another account, and hands out a one-time friend code of profile id 999100000..999199999 (never
  reissued within 30 days, valid 15 min, at most 3 open per account). When the profile sends addbuddy for that id
  (adding the code in game, or the login friend-list sync), the link is made. The device kind ("melonDS" or "DS", never
  the console owner's nickname) comes from the last NAS login of that console. A link follows its profile through a
  self-service restore, its undo (which now needs force once the restored profile has a link, battles or playtime)
  and the admin restore_fc.
- Bot API: `/api/ffc/bot/*`, loopback only, header `X-Bot-Key` = contents of `apiKeyPath` (>= 32 characters; NOT the
  admin apiSecret; failed bot keys have their own 10/min-per-IP limit, separate from the admin one, since 2026-12-09).
  `POST link/start {"discord_id","friend_code"}`, `GET link/status?id=`, `POST unlink {"discord_id","profile_id","mod"}`,
  `GET profiles?discord_id=|all=1` (each with `name`, `ign` = the save's in-game name, `lb_name` = the modded
  leaderboard name, `banned` = an active /api/ban), `GET battles?after=&limit=` (connected + ended only, with both
  Discord ids when linked, `host_banned`/`guest_banned`, and batch 42's `same_console`/`same_network` booleans: the
  two profiles share a console device id / an IPv4 /24 (IPv6 /64) at reservation; never an address or a device id), `GET playtime?discord_id=`, `GET banned` (linked
  profiles with an active ban), `POST transfer {"from","to"}` (moves every link of one Discord account to another; the
  bot moves the ratings), `GET results?a=PID&b=PID&from=RFC3339&to=RFC3339` (confirmed modded-ROM battle reports of
  the pair, either order, window at most 24 h; abandon and single rows left out). Restore reviews (batch 13):
  `GET restore_reviews`, `POST restore_review`, `POST restore_review/undo` (see "Self-service restore" above).
  Live status (batch 14): `GET status` -> counts only (`online`, `matchmaking`, `in_battle` as in `/api/ffc/online`,
  `rooms` = the game's QR2 groups, `commit`, `db`, `uptime_s` of the server process), for the bot's presence and
  its status embed (ffcbot/README.md "Batch 14"); the bot asks once a minute.
- Results, Elo, levels and the leaderboard live in the bot's own database (ffcbot/README.md), not here.

## Ownership checks: friend-bot codes (batch 14, bot key)
How a DS friend add reaches the server: the DS keeps its friend roster on the console. Adding a friend code in the
game is offline; at the next GPCM login the DWC friend sync sends `addbuddy` (`newprofileid` = the code's profile id)
for every roster entry the server doesn't list as a buddy, and this server lists none (WiiLink keeps no buddy table,
`gpcm/friend.go` rebuilds each session's list from these). So the add is seen one-sided, at every login, whether
the other id exists or not (`Add friend: <id> ... Destination is not online` in the log for each roster entry). The
/link flow above relies on the same path (note of 2026-12-06: inferred from those log lines, not yet seen on a
real DS by this batch).
- The "friend bot" is a one-time id per check from the /link challenge range (999100000..999199999; one allocator,
  one 30-day reuse rule for both). It is never a `users` row and nobody can become one: since batch 14 no login,
  restore or profile id update creates or moves a profile to an id the client asks for from 999000000 up (was
  1000000000). In the game it is a friend that never comes online (never mutual, never in a friend list as online);
  the player can delete it afterwards.
- Table `ffc_owner_checks` (kind `restore`, the only one; the Discord player, profile, challenge, R-code, the
  starting mod, created/expires (10 min), `friend_at`, `login_at`, `login_count`, `presented_old`). No IP. Rows
  are kept for good (batch 28; no sweep any more: a challenge id is still not reissued within 30 days, and lookups
  only match unexpired checks). A linked profile needs no check of
  its own: the /link challenge already proved the console.
- `restore` (a bot mod of any approved server since bot batch 21, `/restore check`; `/restore-review action:Check` before bot batch 16): for a candidate of a pending review and the Discord
  player who asked. Two signals, shown apart: **added the code** (`friend_at`: only a console logged in as that
  candidate, whoever was shown the code, i.e. the player) and **connected** (`login_at`: the candidate completed a
  GPCM login inside the window). A console stuck in error 60000 can only show the second: it logs in as the throwaway
  id, gets that id back, and the game disconnects before the friend sync. Connected is weaker: any connect of that
  console counts, whoever is behind it, and stuck players retry; `login_count` and `presented_old` (the login carried
  the profile id of the friend code typed on the restore page, i.e. that save holds it; an edited save can carry any
  id) help judge it.
- Limits (what a check does NOT prove): it shows which console a Discord player controls, not who owns the OLD friend
  code; an attacker who filed the review from their own console passes a check on their own candidate. Mods still
  confirm the code itself. A copied save or the same emulator files pass as the owner.
- Bot API: `POST owner_check/start {"kind":"restore","discord_id","mod_id","ref","profile_id"}` (another kind:
  bad_kind 400; review_not_found 404, review_closed, not_a_candidate, candidate_gone, too_many_checks: 5 open per
  review); `GET owner_check/status?id=` (state `verified` | `connected` | `pending` | `expired`);
  `GET owner_checks?refs=R-12,R-13` (newest first). Log lines `Ownership check` (profile ids and Discord ids only).
  Bot v2 (2026-12-09) uses `banned` (hides banned players, skips their sessions), `transfer` (/transfer; `/mod transfer` since bot batch 16) and
  `results` (finalises a session from confirmed modded-ROM reports, 24 h dispute); see ffcbot/README.md "v2".
  Bot batch 14 (no-show forfeits, round robin, the bracket embed, tournament edge-case fixes) is bot-only: no server
  or bot API change; see ffcbot/README.md "Tournaments, batch 14". Bot batch 16 (command merges, report flow, XP)
  is bot-only too: no server or bot API change; see ffcbot/README.md "Batch 16". Bot batch 17a (player UX: Get
  started panel, who-won buttons, profile card, leaderboard buttons, live leaderboard, linked role) is
  bot-only as well: no server or bot API change, no bot database migration; see ffcbot/README.md "Batch 17a".
  Bot batch 17b (looking-for-battle board, status additions, rematch button, achievements, weekly highlights, season
  recap, rating-tier roles, context menus, mod-editable error codes) is bot-only too: it reads the existing `status`,
  `profiles`, `banned` and `battles` routes; see ffcbot/README.md "Batch 17b".
  Bot batch 17c (pickers, correction previews, tournament threads, events and export, the mod dashboard, the data
  page) is bot-only too: it uses the existing bot routes (`restore_reviews`, `profiles`); see ffcbot/README.md
  "Batch 17c". The final command list and `/setup` options after all three: ffcbot/README.md "Batch 17".
  Bot batch 18 (`/setup create_channels`: creates every missing bot channel with its permission overwrites under an
  "FFC BOT" category, preview first) is bot-only too: no server or bot API change, no bot database migration (the bot
  then needs Manage Channels and Manage Roles); see ffcbot/README.md "Batch 18".
  Bot batch 19 (the Get-started panel and the looking-for-battle board stay the last message of their channel: after
  a bot post there, such as a ✅ link announcement or a battle ping, they are re-posted at the bottom once the channel
  is quiet for 60 s and the old copy deleted; no longer pinned, no pings) is bot-only too: no server or bot API
  change, no bot database migration; see ffcbot/README.md "Batch 19".
  Bot batch 20 (short, scannable player text: /help topics of at most 8 lines with topic buttons, each rule explained in
  one /help topic, the action first on battle posts) is bot-only too: text and help buttons only, no server or bot API
  change, no bot database migration; see ffcbot/README.md "Batch 20".
  Bot batch 22 (a tier choice on the looking-for-battle board, "Any tier", a configured label or typed text; and a
  vivosaur tier list, `/tierlist`, kept by mods of any approved server with `/mod tier-set|tier-remove`) is bot-only:
  no server or bot API change; bot database: new table `vivosaur_tiers` and column `lfb_entries.tier` (idempotent, at
  start); new optional config keys `tier_labels` and `vivosaur_names`; see ffcbot/README.md "Batch 22".
  Bot batch 23 (the official vivosaur roster with short and long names embedded in the bot, the tier list seeded once
  from the community list, and a tier-list image the mods upload with `/mod tier-image`, the only thing /tierlist
  prints) is bot-only: no server or bot API change; bot database: new table `tier_list_image` and meta key
  `vivosaur_tiers_seeded` (idempotent, at start); default `tier_labels` now ten labels; see ffcbot/README.md "Batch 23" (credit there).
  Bot batch 25 (`/vivo`: one vivosaur's stat card with its tier, skills and more; /tierlist is the image only) is
  bot-only: no server or bot API change; bot database: meta key `vivo_emojis` only; see ffcbot/README.md "Batch 25".
  Stats from the game data (FFC decomp project).
  Bot batch 29 (three channels #start-here, #battles, #mod with `/mod setup consolidate`; nine player commands and one
  /mod command with groups) is bot-only: no server or bot API change, no bot database migration; see ffcbot/README.md
  "Batch 29".

## Stats collection for the ops dashboard (ops 2026-12-07, owner: "Implement all")
Off unless config.xml `<ffcStats><enabled>true</enabled>` (`backupDir` default `/var/backups`, `backupGlob` default
`wwfc-*.sql.gz`, `countryDB` default empty). Turning it on also runs the ffcplay tracker (battles, playtime) even with
`<discordBot>` off. Days are server days (`<discordBot><dayResetZone>/<dayResetHour>`, 06:00 America/New_York). Tables
in database/ffc_stats.go; writes go through bounded queues off the game paths. No table stores an IP address.
- `ffc_searches`: one row per Battle with Anyone search (GPCM status 3): started/ended, outcome `matched` (status 2/6
  or the RESV_OK, with opponent and match type when known), `cancelled` (back to the menu), `disconnect`, `timeout`
  (15 min), wait in ms. The ffcmatch hold is not separated out ("held" is not an outcome).
- `ffc_battles.who_left` (batch 150: a console the relay last heard 5 s or more before the other one left): `host`, `guest`, `both` (the other side had already left its match status) or `unknown`
  (NATNEG failure, timeout, restart). Empty with stats off. The players' TCP round-trip time is measured in the
  frontend process only (main.go logGPCMLoginRTT); since batch 37 only its bucket is stored (`logged_in` event).
- `ffc_downloads`: per day, kind (`bonus` ids 1-64, `news` 65-99, `mail` 165-180, `boot` manifest + answer, `package`
  part) and item: requests and distinct players. Distinct players are counted in memory with a random per-day salt
  and a hash of the DWC userid; only the count is stored. After a restart the day's distinct count starts again from
  0 and the stored value never goes down (GREATEST), so it can undercount on a restart day.
- `ffc_restore_funnel`: per day, restore page views, submits, successes, rejections by player-facing category,
  rate-limited submits, ambiguous rejections and their total candidate count (no names).
- `ffc_daily_snapshot`: per day, logins and peak online (sampled every minute), distinct players (profiles with a
  playtime row), connected battle sessions, disk use of the working directory's filesystem and the newest backup's
  age. Updated hourly, finalized right after the day's reset.
- `ffc_country_daily` (only with `countryDB`, an OFFLINE .mmdb file such as DB-IP Lite read once at start by
  ffccollect/mmdb.go): logins per day per country (`ZZ` = unknown). The login IP is looked up in memory and never
  stored here; the privacy page says so only while it is on.
- `ffc_online_samples` (batch 37): every 15 minutes (row time = the quarter hour, UTC), the `/api/ffc/online`
  counters: `online`, `matchmaking` (QR2 sessions: searching / hosting / in a match), `in_battle`, `modded`, `vanilla`.
  Counts only; the primary key on `sampled_at` serves time-range reads. A restart inside a quarter keeps the first row.
- `GET /api/ffc/admin/stats_daily?days=N` (moderator, default 14, max 120): snapshots, downloads, restore funnel,
  country totals and searches per day (counts by outcome, median wait, median wait of matched searches).
- ffcbot `bot_events` (its own database): link_started/done/expired, report_posted/answered, final, disputed,
  expired, voided, with the match id; mods see 7-day counts with `/mod stats` (`/stats` before bot batch 16).


## Batch 37 (2026-12-15, owner approved): data collection, GP error replies, red-team fixes
- Deploy markers: the `backend_started` event's data has `commit` (the running release commit) and, when ops wrote
  one, `reason`: `echo "batch 37 install" | sudo -u wwfc tee /opt/wfc/state/start_reason` right before the restart
  (read once at backend start, printable ASCII, <= 120 characters, then the file is removed). `backend_stopped` is
  unchanged.
- Error 60000 (batch 97): the DS compares the profile id with the one in its save by itself and hangs up right after the
  login, so the server sees a login without any status: log line `LOGIN-NO-STATUS`, event `ffc_login_no_status` (profile_id,
  created). `ffc_profile_id_mismatch` is only for a login that asks for another id, which a stock DS never does.
- Patch funnel: `ffc_downloads` kind `patch`: item `page` = GETs of /ffc/patch, item `<file name>` = complete (200)
  downloads of the patch file (HEAD, 304 and rate-limited requests not counted), per server day; `unique_players` =
  distinct addresses (IPv6 by /64), counted in memory with the day's random salt; no address is stored.
- Login RTT: the `logged_in` event has `rtt_bucket` (`<50`, `50-100`, `100-200`, `200+` ms: the kernel's smoothed
  TCP RTT at the \login\ packet, measured by the frontend and passed to the backend with that packet). Never the raw
  time. Client type (melonDS or DS) is not added: the dashboard can join on the console's NAS login.
- Local PvE events (stored in `events`): `pve_started` {profile_id, team: server | player | none} when a console asks
  for the PvE record (the modded ROM's matchmaking timeout turned into a CPU battle), and the existing `pve_result`
  (now also stored, not only sent to webhooks). The ROM's decision to offer PvE is not visible to the server; an
  "offered" count is the Battle with Anyone searches that ended without a match (`ffc_searches`).
- Team Plaza activity: `ffc_downloads` kind `plaza`, item = the Sake operation (CreateRecord, UpdateRecord,
  SearchForRecords, GetSpecificRecords, GetRandomRecords, RateRecord, ...): requests per server day by authenticated FFC
  players and `unique_players` (profile ids hashed in memory). Event-team windows (`ffc_plaza_events`) are not split out.
- QR2 hijack guard (red team S1): the QR2 challenge reply is checked (gsmsalg) and only the correct one authenticates
  a session (`<qr2ChallengeCheck>`: `enforce` default, `log` = old behaviour). A `dwc_pid` claim from outside the /24
  (IPv6 /64) of the profile's GP login: `<qr2IPCheck>` `enforce` (refused; in config_example.xml) | `watch` (logged with
  the profile id only, counted) | `off`. Counts: event `qr2_ip_check` {profile_id, mode, action} in `events`, and
  `qr2_ip_check` {would_refuse, refused} in `/api/ffc/admin/dashboard` (since start). `qr2StrictIP` (exact IP) still
  wins when on. Before installing: `journalctl -u wwfc --since -14d | grep -c "QR2 challenge OK"` must be > 0 and
  `... | grep -c "QR2 challenge MISMATCH"` 0 for real players; otherwise set `<qr2ChallengeCheck>log</qr2ChallengeCheck>`.
- Restore squatting (red team S-P2): a valid self-service restore whose friend code's profile was active here in the
  last 30 days (a `logged_in`/`logged_out` event as that profile, another console's save asking for it in
  `ffc_profile_id_mismatch`, or a restore of it to another console) becomes a pending mod review, reason
  `old_profile_recently_active` (the batch 12 flow: `needs_admin` + R-code; mods use `/restore`). The candidate's own
  console asking for the id (the normal error-60000 case) does not count. Needs `<eventReporting><logToDatabase>`.
- Restore from another network (batch 169): the page has to be opened from the network (/24, /64) of the console's last login; from
  another one the restore becomes a pending mod review, reason `other_network`.
- Restore with several saves under one name (C2b, owner): when more than one fresh profile matches the typed name and
  exactly one of them is logged in to GPCM right now, that save is the target (one save per console can be online);
  it then goes through every single-candidate check (already restored, in use, reserved, leftover data, recently
  active review, per-console limit). None or several online: the `ambiguous_profile` review as before; with none
  online the answer's category is `go_online` (with the R-code) and the page says "Go online with your new save
  (Nintendo WFC settings → connect), keep it connected, then submit again." Counting attempts, not rows (one row per
  candidate; a retry that joins an open review writes no row): events `ffc_self_restore_review` with reason
  `ambiguous_profile` (one per attempt since batch 12), plus, for the older rejected rows, `SELECT count(DISTINCT
  (ingame_name, created_at)) FROM ffc_restore_requests WHERE reason = 'ambiguous_profile' AND review_ref = 0` (the
  rows of one attempt share the transaction's created_at).
- /link confirmations: the server cannot see who asked for an added code, so it limits what a link can do.
  Server mitigations in batch 37: (1) a console that already belongs to one
  Discord account (one of its saves is linked there) is never linked to another account by a challenge: the request
  closes as `failed` (cost: a console shared by two people with their own Discord accounts needs a mod for the
  second link); (2) every completed or refused link is an `ffc_discord_link` event {profile_id, discord_id, result}
  in `events`, so mods can audit and undo (`/mod unlink-player`). The bot's link steps already warn players never to
  add a code someone else sends. Options for later (bot side): the bot posts "<name> was linked to @user" in the
  player's server so a victim notices; or a second step where the linked account must answer within N minutes in a
  channel the victim sees.
- Challenge pool (red team B4): a /link or ownership-check challenge id is held for 30 days only while it may sit in a
  console's roster (its request was completed, is still open, or the id was issued to the same profile); an id that
  was never added is free for other profiles once its request expires (a roster entry can only complete requests of
  the profile that added it). Caps per 24 h: `MaxLinkRequestsPerDay` 10 /link starts per Discord account
  (`too_many_requests`), 10 ownership checks per Discord player and 30 per starting mod (`too_many_checks`). New
  indexes (discord_id, created_at) on `ffc_discord_link_requests` and `ffc_owner_checks`.
- Match names (red team S4): a result report carries both players' names as the reporter's console has them, so a
  modified console could set its opponent's public name. Each side of a stored row now gets its own name from its own
  GP login (`users.last_ingamesn`); only an unknown reporter falls back to the name in its own report, an unknown
  opponent gets "". Names are cleaned (control, bidi, format characters dropped, <= 20 characters) when stored and
  again on every stats view (older rows). The modded leaderboard name still wins where set. Chosen over running the
  reporter-supplied names through the profanity filter: a filtered forged name is still forged.
- `/api/baninfo?q=NG<device id>` is loopback only (403 `device_id_lookup_not_public` otherwise): it linked a console's
  alt accounts and ran a recursive query for anyone. Friend code / profile id lookups (the /ffc/bans page) unchanged.
- CORS: `Access-Control-Allow-Origin: *` is sent only on public routes; admin (`adminGuard`), loopback-only
  (`/api/groups`) and bot API answers and their OPTIONS preflights carry none.
- IPv6: the public `/api/ffc/*` limit, the admin failed-auth limit and the bot failed-key limit count an IPv6 client by
  its /64 (as the restore and patch limiters already did). The host has no IPv6 today.
- Source footer (AGPL): the repository is public and update.sh only deploys commits that are on it, so the owner
  approved the default GitHub link. No code change: in the live `/opt/wfc/config.xml` delete the line
  `<sourceURL>request</sourceURL>` (absent = `https://github.com/totomam/wfc-server-FFC`; or set it to that URL),
  then restart. The footer then links `https://github.com/totomam/wfc-server-FFC/tree/<running commit>` (the commit
  comes from the binary's build info; update.sh builds from the git checkout, so it is set).
- GP error replies (decomp: only 0x0603, 0x0901, 0x0B01 are non-fatal; any other error drops the DS: 61010 login,
  81010 matchmaking, 91010 otherwise): `\getprofile\` of an unknown profile -> 0x0901 with the request's `\id\` (was
  0x0A01); unrelayable match messages (no QR2 address yet, QR2 session gone, stale reservation, no search id) ->
  dropped, no reply (were 0x0900); `\authadd\` from a non-friend -> ignored (was 0x0701). Unchanged on purpose:
  `\bm\` to an offline friend (no GP error; RESV_DENY in the friend's name), `\addbuddy\` of an unknown/offline
  profile (no reply), 0x0901 for a `\bm\` to a non-buddy (non-fatal), malformed messages and parse errors (only a
  modified client), and every login failure, ban, kick, rate limit and "disconnected by another login".
