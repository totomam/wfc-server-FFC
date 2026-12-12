# wfc-server-FFC

Fork of [WiiLink24/wfc-server](https://github.com/WiiLink24/wfc-server) (AGPL-3.0, see LICENSE) to host
**Fossil Fighters: Champions** (VDEE, GameSpy `dental2ds`) online: regular PvP and Team Plaza.

Branch `ffc` = upstream `main` + two FFC patches:
1. `nas`: fix the `/pr` name check for DS games (any DS game).
2. `sake`: Team Plaza support (Sake ops, `dental2ds/tbl_main_na` table, game ID 3026).

Admin API (`/api/ffc/admin/*`, `/api/ban` ...): GET sends the apiSecret in header `X-API-Secret` (no `?secret=`),
POST in that header or the JSON `"secret"`; 10 failed auths/min per IP -> 429. Keep it behind an SSH tunnel.

Personal data (NET-22): `wwfc purge [days]` (daily cron from deploy/vultr_setup.sh) clears IPs, device IDs, friend
codes, last in-game names and raw match reports older than `personalDataRetentionDays` (config.xml, default 365 = 1 year, human decision 2026-11-10);
webhooks never carry IPs, device IDs or friend codes (logging/webhook.go).

Tests: `go test ./...`; game-side conformance test and docs live in the FFC decomp repo (`docs/online/`).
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
  `<eventTypes>` (best a separate webhook/channel, e.g. #who-is-online). `all` also sends the IP events: avoid it
  on a public channel.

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
  them (re-read within 5 s of a change; `"enabled": false` = stock rank/region/rematch behaviour).
  `widen_hoststate`, `hold_empty_ms` and the friend-match keys are switched only by their own keys, independent of `enabled`: a missing key
  (or no ffc_match.json at all) = off, so deploying a new build never turns them on by itself.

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
  exclusive). While a window is open and `package/<game>.<event>.bin` exists, the Nd `package` action serves it
  instead of `<game>.bin`; `balance/<game>.<event>.bin` overrides the table the same way when present. First open
  window wins; no file = base. Players get it at the next Wi-Fi menu visit; stock games never ask.
- Each event package = a FULL signed package (hack code + reskin) with a HIGHER counter than the base one; after the
  event re-sign the base package with a higher counter again (the loader refuses lower counters until a restart).

## Rule-set modes (ffc-decomp ROADMAP #44, s106)
- `package/modes.tsv` (copy `modes.example.tsv`): `<mode>\t<display>` (<= 4 lines, display <= 20 ASCII; `default` =
  the base `<game>.bin` files). Nd action `modes` returns the list; `package`/`balance` with `attr1=<mode>` serve
  `package/<game>.<mode>.bin` / `balance/<game>.<mode>.bin` (missing -> base). The s106+ modded ROM asks "Play this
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

## Discord bot data: battles, playtime, account links (ops 2026-12-06, server part of ffcbot/)
- Off unless config.xml `<discordBot><enabled>true</enabled><apiKeyPath>/etc/ffc/bot-api-key</apiKeyPath></discordBot>`.
  Tables are created either way (`database/ffc_play.go`); package `ffcplay` records, the bot (ffcbot/) reads.
- Battles (`ffc_battles`): one row per RESV_OK pairing (any match type), written when it ends: `host_pid` = the side that
  answered RESV_OK, `guest_pid` = the side that sent RESERVATION, `mtype` (0/1 Anybody, 2/3 friends), NATNEG pair result,
  `connected` (result 1), `end_reason`: `left_match` (a player's GP status left 2/6, >= 10 s after NATNEG),
  `disconnect`, `natneg_failed`, `no_natneg` (no result within 60 s), `superseded` (a new reservation), `timeout` (3 h),
  `server_restart`. The server cannot see who won.
- Playtime (`ffc_playtime_daily`, per profile per SERVER day: starts at `<discordBot><dayResetHour>` (default 6):00 in
  `<dayResetZone>` (default America/New_York, follows daylight saving); rows written before 2026-12-07 are UTC days
  and stay as they are): in a match (status 2/6) counted up to 2 h per unbroken stretch (owner 2026-12-09: rematches inside a session send no status; the cap stops a console left in a finished battle from earning),
  searching (3) up to 10 min, menu only 3 min after the player's last non-keep-alive command; a 15 min gap or the
  connection closing ends a stretch. Credited to the server day each part of an interval falls in (an interval that crosses the reset is split);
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
  Discord ids when linked and `host_banned`/`guest_banned`), `GET playtime?discord_id=`, `GET banned` (linked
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
/link flow above relies on the same path (REVIEW.md 2026-12-06: inferred from those log lines, not yet seen on a
real DS by this batch).
- The "friend bot" is a one-time id per check from the /link challenge range (999100000..999199999; one allocator,
  one 30-day reuse rule for both). It is never a `users` row and nobody can become one: since batch 14 no login,
  restore or profile id update creates or moves a profile to an id the client asks for from 999000000 up (was
  1000000000). In the game it is a friend that never comes online (never mutual, never in a friend list as online);
  the player can delete it afterwards.
- Table `ffc_owner_checks` (kind `verify` | `restore`, the Discord player, profile, challenge, R-code, the starting
  mod, created/expires (10 min), `friend_at`, `login_at`, `login_count`, `presented_old`); `ffc_discord_links.verified_at`.
  No IP. Rows older than 30 days are swept daily (they keep challenge ids unique meanwhile).
- `verify` (`/verify` in the bot, optional): a profile linked to that Discord account adds the code -> `verified_at`
  (the bot's "verified owner"). A link made through the /link challenge starts verified; a `transfer` and a link
  moving through a restore, its undo or the admin restore_fc clear it (the proof was another account's / profile's).
  Links made before batch 14 have none until the player runs /verify.
- `restore` (a main-server mod, `/restore-review action:Check`): for a candidate of a pending review and the Discord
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
- Bot API: `POST owner_check/start {"kind":"verify","discord_id","friend_code"}` (not_linked, too_many_checks: 3 open
  per account) or `{"kind":"restore","discord_id","mod_id","ref","profile_id"}` (review_not_found 404,
  review_closed, not_a_candidate, candidate_gone, too_many_checks: 5 open per review); `GET owner_check/status?id=`
  (state `verified` | `connected` | `pending` | `expired`); `GET owner_checks?refs=R-12,R-13` (newest first). Log
  lines `Ownership check` (profile ids and Discord ids only).
  Bot v2 (2026-12-09) uses `banned` (hides banned players, skips their sessions), `transfer` (/transfer) and
  `results` (finalises a session from confirmed modded-ROM reports, 24 h dispute); see ffcbot/README.md "v2".
  Bot batch 14 (no-show forfeits, round robin, the bracket embed, tournament edge-case fixes) is bot-only: no server
  or bot API change; see ffcbot/README.md "Tournaments, batch 14".

## Stats collection for the ops dashboard (ops 2026-12-07, owner: "Implement all")
Off unless config.xml `<ffcStats><enabled>true</enabled>` (`backupDir` default `/var/backups`, `backupGlob` default
`wwfc-*.sql.gz`, `countryDB` default empty). Turning it on also runs the ffcplay tracker (battles, playtime) even with
`<discordBot>` off. Days are server days (`<discordBot><dayResetZone>/<dayResetHour>`, 06:00 America/New_York). Tables
in database/ffc_stats.go; writes go through bounded queues off the game paths. No table stores an IP address.
- `ffc_searches`: one row per Battle with Anyone search (GPCM status 3): started/ended, outcome `matched` (status 2/6
  or the RESV_OK, with opponent and match type when known), `cancelled` (back to the menu), `disconnect`, `timeout`
  (15 min), wait in ms. The ffcmatch hold is not separated out ("held" is not an outcome).
- `ffc_battles.who_left`: `host`, `guest`, `both` (the other side had already left its match status) or `unknown`
  (NATNEG failure, timeout, restart). Empty with stats off. The players' TCP round-trip time is measured in the
  frontend process only (main.go logGPCMLoginRTT) and is not stored.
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
- `GET /api/ffc/admin/stats_daily?days=N` (moderator, default 14, max 120): snapshots, downloads, restore funnel,
  country totals and searches per day (counts by outcome, median wait, median wait of matched searches).
- ffcbot `bot_events` (its own database): link_started/done/expired, report_posted/answered, final, disputed,
  expired, voided, with the match id; mods see 7-day counts with `/stats`.

