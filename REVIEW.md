# Discord integration: review notes (ops, 2026-12-06)

Base: release e1f2a7d content (scratchpad/sake_ranges HEAD 92c1efb). Three commits on top, NOT installed, NOT pushed,
bot NOT started against Discord.

| commit | what |
|---|---|
| 4a39132 | server: battle records, active playtime, Discord links, loopback bot API (all off unless configured) |
| 9310f96 | ffcbot/: the bot (separate Go module) + deploy/ffcbot.service |
| 1091b6b | self-restore: fresh-snapshot re-check after the candidate lock (fixes a flaky race the link move made more frequent) |

Patch: `scratchpad/discord_feature_patches/ffc-discord-on-e1f2a7d.mbox` (3 patches; applies with `git am` on 92c1efb and
reproduces this tree exactly). sha256 in the `.sha256` file next to it.

## Server part (module wwfc)
New files: `ffcplay/` (playtime.go, tracker.go, ffcplay_test.go), `database/ffc_play.go` (+ `_db_test.go`),
`api/ffc_bot.go` (+ `_test.go`). Hooks (one line each, memory only, own short mutex, never blocks):
- `gpcm/main.go`: `ffcplay.Command` before each logged-in packet's commands (keep-alive-only flag), `ffcplay.Closed` on
  close, `Configure` at start, `Shutdown` flush.
- `gpcm/friend.go`: `ffcplay.Status` after a valid status; `ffcplay.Friend` on addbuddy (challenge ids only matter).
- `gpcm/message.go`: `ffcplay.Reserved(host=RESV_OK sender, guest=reserver, mtype)` at the end of a successful RESV_OK munge.
- `natneg/report.go`: pair result -> `ffcplay.NatnegResultAddr` (profiles via `qr2.ProfileIDByAddr`).
- `nas/account.go`: `ffcplay.NoteDevice(userID, devname)` keeps only "melonDS"/"DS", never the owner nickname.
- `database/restore_requests.go`, `database/user.go`: a Discord link follows its profile through self-restore, undo
  and admin restore_fc (same transaction); the leftover-data check also counts the three new per-profile tables.
- `database/schema.go`: `CreateFFCPlayTables` in UpdateTables. `common/config.go`: `<discordBot>`.
- FFC.md section "Discord bot data"; config_example.xml `<discordBot>` block.

Config keys: `<discordBot><enabled>` (default false), `<apiKeyPath>` (file, >= 32 chars; empty/missing = bot API 404).
Tables (created always, written only when enabled): `ffc_battles`, `ffc_playtime_daily`, `ffc_discord_links`,
`ffc_discord_link_requests`.
Bot API (loopback only regardless of adminLoopbackOnly, header X-Bot-Key, shares the admin 10/min failed-auth limit):
`POST link/start`, `GET link/status`, `POST unlink`, `GET profiles`, `GET battles`, `GET playtime` under `/api/ffc/bot/`.

Behaviour notes:
- Playtime rules exactly as given to the owner (match 45 min/stretch, search 10 min/stretch, menu 3 min after last
  non-"ka" command, 15 min gap or close ends a stretch); credited to the UTC day of each interval's end.
- Battle end = a player's status leaves 2/6 at least 10 s after NATNEG success (statuses flicker at the start), or a
  disconnect, a new reservation by either player, 3 h, or a server restart. No NATNEG result in 60 s -> `no_natneg`.
- Undo of a self-restore now needs `force` once the restored profile has a Discord link, battle or playtime row
  (same rule as match_results today). With `<discordBot>` enabled, playtime rows appear as soon as the restored
  player plays, so most undos will need force. Intended, but a behaviour change worth knowing.

## Bot (ffcbot/, own go.mod: discordgo v0.29.0, pgx/v5 v5.13.0, gorilla/websocket pinned to the GO-2026-6278 fix)
Files: main.go, config.go, api.go (server client), store.go (own DB), report.go (state machine), elo.go, levels.go,
render.go, perms.go, bot.go (Discord handlers + loops), tests, README.md (install + rollback), ffcbot.example.json
(owner's TEST server ids), deploy/ffcbot.service (own user, MemoryMax 64M, TasksMax 64, LoadCredential for
`discord-token` and `bot-api-key`, ProtectSystem=strict etc.). Intents: Guilds only. Leaves unconfigured servers.
Interactions are acknowledged before slow work (Discord's 3 s limit). Initial battle posts ping only the two players;
everything else is sent with no allowed mentions.

Choices I made where the owner left numbers open (all in README.md): levels = 1 XP per active minute capped at 120/day
+ 20 XP per confirmed match, level n at 50·n·(n−1) XP, roles "FFC Level 5/10/15/20/30/40/50"; leaderboard top 20;
weekly post Monday 18:00 UTC; W/L on the board counts rated matches only; a player may change their answer until the
match is final, and the 24 h window runs from their FIRST answer; disputes never time out (mods decide); battle posts
go to every configured server where both players are members.

## Test results (go1.26.11, this tree)
- `gofmt -l .`: only `ffcstats/news.go` (already unformatted in the base). `go vet ./...` clean (both modules).
- `go test ./...` (wwfc): all 24 packages ok.
- DB tests on a THROWAWAY Postgres (scratchpad cluster on 127.0.0.1:55432; `PGPORT=55432` because older tests hard-code
  127.0.0.1): `go test ./database ./sake ./api` ok; new `TestFFCPlayPostgres`, `TestFFCDiscordLinkFollowsRestorePostgres`
  ok (x3, and under -race). `TestSelfServiceRestoreConcurrentPostgres`: 0/30 failures with 1091b6b (3/15 without it,
  0/15 on the base).
- `go test -race` on ffcplay, gpcm, natneg, nas, database: ok. api under -race -count=2: DATA RACE in
  `TestFFCSelfRestoreEventsReachCallback` (api/main_test.go:33), identical on the unmodified base (known).
- ffcbot: 18 tests ok (report state machine incl. 24 h rule, change of mind, dispute, mod resolve, expiry, void window;
  Elo basics, K switch at 10, DNF/self/pair-day cap, void replay; board rules; levels; permissions; rendering; config;
  store on a throwaway DB), -race x3 ok. `-check` mode ran ok with fake credentials.
- Contract test (removed afterwards): the real `/api/ffc/bot/*` handlers on the throwaway DB, called with the bot's
  real client: link start/status/complete/profiles/battles/playtime/unlink, other-account refusal, wrong key 401: pass.
- govulncheck: ffcbot "No vulnerabilities found"; wwfc: the same 2 findings as the base (GO-2026-5004, GO-2026-4518).

## Not done / unsure
- Nothing ran against Discord (no gateway connect, no real commands/buttons/edits): first real run should be the
  owner's test server. discordgo calls are standard but unverified live.
- Status semantics (2/6 in match, flicker at start/end) come from the live logs; the end heuristic is untested on a
  live battle. Watch `journalctl -u wwfc | grep FFCPLAY` and `ffc_battles.end_reason` after enabling.
- That the game sends `addbuddy` for a friend code with no real profile behind it (at the login friend sync) is
  inferred from the logs (every friend shows "Add friend: ... Destination is not online"), not tested with a real DS.
- The unit file was not run under systemd here (no root); `systemd-analyze verify` only complains the binary path
  does not exist yet. MemoryMax 64M is a guess for discordgo + state; check RSS after a day.
- Install needs `/etc/ffc` readable by wwfc for the key (README step 1 makes it root:wwfc 750, key 640; the Discord
  token stays root 600 and reaches the bot only via LoadCredential).
- The modded-ROM Elo (`/api/ffc/leaderboard`, match_results) and this bot's Elo are separate ratings.
- The throwaway Postgres cluster (scratchpad/pgtest, port 55432) is stopped; restart with pg_ctl -D scratchpad/pgtest/data -o "-p 55432 -k scratchpad/pgtest -c listen_addresses=127.0.0.1" start to rerun DB tests.

## 2026-12-07: session score reports (bot) + server day
Owner decisions after the first live data: one server battle record is a whole SESSION (55 min of nothing between
connect and leave in the owner's own test; rematches are console to console). The bot now:
- posts once per session of >= 2 minutes (shorter = stored as `skipped`, no post);
- asks for a score: "Report score" opens a Discord modal (My wins / Their wins / Draws, 0-20 each, empty = 0, total
  >= 1) plus "Didn't finish"; claims are stored in the session's A/B frame as `s<a>-<b>-<d>` or `dnf` (score.go);
  equal claims = agreement, everything else (24 h rule, 7-day expiry, dispute, void) unchanged;
- mod queue: "Use <A>'s score / Use <B>'s score / Void";
- Elo per SESSION: more battle wins = session win, equal wins (incl. draws only) = 0.5; K 40 for 10 rated sessions
  then 20; caps per server day: 3 rated sessions per pair, 20 per player; capped sessions recorded, unrated;
  session W-L-D and battle W-L-D in /profile, session W-L-D on the board (5 rated sessions to appear);
- XP: playtime 1 per active minute, max 240 per day (4 h); match XP 20 per RATED session only (same daily caps as
  rating; voids take it back via the replay);
- server day = 06:00 America/New_York (config `rating_day`, IANA zone so it follows DST, tzdata embedded);
  weekly post Monday 13:00 America/New_York (config `weekly_post.hour` + `zone`; old `hour_utc` still read as UTC).
  OPS: the live /etc/ffcbot/ffcbot.json still has `"hour_utc": 18` (= Monday 18:00 UTC); change it to
  `"hour": 13, "zone": "America/New_York"` when deploying.
- Bot DB migration on start (idempotent): matches.capped, ratings.draws/battle_wins/battle_losses/battle_draws; old
  'a'/'b' answers become one-battle scores.
Tests: `go vet` clean, gofmt clean, `go test ./...` 29 tests pass, `-race -count=3` ok, store test on the throwaway
Postgres ok both on a database holding the earlier schema and on a fresh one.
Unsure: Discord modal limits used here (title/labels <= 45 chars, 3 short text inputs, max_length 2) are within the
documented limits but not yet seen live; a modal submit is acknowledged with a deferred message update, which
Discord allows for modals opened from a message component.

## 2026-12-07: server day for playtime (wwfc, separate commit)
- common/serverday.go: the server day rule (default 06:00 America/New_York, DST-aware, tzdata embedded);
  config.xml `<discordBot><dayResetZone>America/New_York</dayResetZone><dayResetHour>6</dayResetHour>` (both
  optional, those defaults; a bad value prints a warning and keeps the default, the server still starts).
- ffcplay: ffc_playtime_daily.day is now the server day; a credited interval that crosses the reset is split
  between the two days (before: the whole interval went to the UTC day of its end).
- Bot API playtime `today` / `last_7_days` are server days.
- Existing rows (Dec 6-7 2026, UTC days) are left as they are.
Tests: go vet clean, gofmt clean (except the pre-existing ffcstats/news.go), go test ./... ok, DB tests (database, sake,
api) on the throwaway Postgres ok, -race -count=3 on ffcplay, common, gpcm, natneg ok. New tests: split across the
winter reset, no split at UTC midnight, spring-forward and fall-back Sundays, capped stretch credits nothing, a
configured UTC rule, bot API "today" before/after the 2027-03-14 reset.

## 2026-12-07: ranks 1-10 and quarterly seasons (bot only; replaces levels)
- Season XP = playtime (1/active min, max 240 per server day) + 20 per rated session started in the season.
- Ranks by season XP: 0 / 50 / 125 / 250 / 500 / 1,000 / 2,000 / 3,500 / 6,500 / 12,000 (config `rank_xp`, default
  ranks.go DefaultRankXP; basis: Rank 10 = 3 rated sessions + ~75 active min every day ≈ 135 XP x ~91 days).
- Roles "FFC Rank 1..10" (Rank 10 highest, kept in their slot under the bot's role), exactly one per linked member;
  the old "FFC Level N" roles the bot made are deleted on the first sync (stored ids + exact name pattern).
- Seasons: quarters at 06:00 America/New_York; Season 1 = launch -> 2027-04-01 06:00 ET (`seasons.first_season_end`).
  At a season start: final XP/ranks saved (season_results), "Season N ended" top-10 post in the leaderboard channel,
  roles reset to Rank 1. /profile: season rank, XP, XP to next rank, last season's final rank. Elo not reset.
- New bot tables: rank_roles, member_ranks, season_results (level_roles/member_levels only read to delete old roles).


## Stats collection batch (2026-12-07, on 8d75c5a = release 822ff02)
Owner: "I agree with ALL the subagents findings. Implement all" (the missing-data audit's "start collecting" list).
Commits: 5d0aae4 (config, tables, search log, battle who_left), f4188da (ffccollect: downloads, restore funnel,
country totals, daily snapshot; hooks in gpcm, nas, api), c95004f (GET /api/ffc/admin/stats_daily, privacy line),
ef1db94 (ffcbot bot_events + /stats, docs). Details: FFC.md "Stats collection for the ops dashboard".
- Config: `<ffcStats><enabled>` default false (everything off; no behaviour change on install). `backupDir`
  /var/backups, `backupGlob` wwfc-*.sql.gz, `countryDB` empty (= no country totals). Enabling stats also starts the
  ffcplay tracker even with `<discordBot>` off.
- Tables (created on start, empty until enabled): ffc_searches, ffc_downloads, ffc_restore_funnel,
  ffc_daily_snapshot, ffc_country_daily; column ffc_battles.who_left (added with the ffc_play tables so InsertBattle
  works in every test setup). ffcbot: bot_events (own database). database.SelfServiceRestoreResult gains Candidates.
- Not done / limits: TCP RTT per battle side (measured only in the frontend process; needs an RPC change);
  "held" search outcome (ffcmatch holds are not separated); distinct download players can undercount on a restart
  day (in-memory per-day salted set, stored with GREATEST).
- Ops to enable after install: config.xml `<ffcStats><enabled>true</enabled></ffcStats>` + restart at a quiet time.
  Country totals additionally need an offline .mmdb readable by the wwfc user (e.g. DB-IP Lite country, ~10 MB) and
  `<countryDB>`; the privacy page then mentions it. The wwfc sandbox can read /var/backups names/mtimes (files are
  root 600: only stat is needed).
- Tests (go1.26.11): gofmt clean except the pre-existing ffcstats/news.go; go vet ./... clean; go test ./... all 25
  packages ok; DB tests on throwaway Postgres :55432 (FFC_TEST_PG=1) database/sake/api ok incl. new
  TestFFCStatsPostgres; race x2 on ffcplay, ffccollect, gpcm, nas, natneg, common ok; api race: only the known
  pre-existing TestFFCSelfRestoreEventsReachCallback race (same on 8d75c5a); the new api tests pass x5 under race.
  ffcbot: vet, go test, -race ok; store tests (TestStorePostgres, TestStoreEventsPostgres) ok on a throwaway db.
  govulncheck wwfc: the 2 known pgx findings (GO-2026-5004, GO-2026-4518), unchanged; ffcbot: none.

## Bot v2 (2026-12-09, owner "Do all" on the combined bot audit; on a68ed32)
Server commits first (each with tests): f26ddf9 (ffcplay: no 45-min in-match playtime cap), 28d4053 (bot API: own
failed-auth limiter, `banned`/`ign`/`lb_name` profile fields, battle `host_banned`/`guest_banned`, GET banned,
POST transfer, GET results). Then the bot commit. Details: ffcbot/README.md "v2".
- Bugs fixed: tournament sets decided by more wins (exact ties flagged, keep adding up); poll cursor moves only after
  a stored battle, posts retried; late second answer after the 24 h window and answers after expiry refused;
  "(unrated tournament)" label, "(rating pending)" when a replay failed; voids/score changes recompute tournament
  sets with rollback when nothing downstream was played (else mods are told), mods correct decided sets; several
  sessions per set. Likely bugs: Ready acks first; rank-role retries and rejoin re-checks; one timeout per session
  in the tick, replay retried. Nits: weekly_last after a successful post; 48 h dispute reminder; /stats via
  CanModerate; rune-safe cuts; set-result text; bounded Swiss backtracking (20k steps, then greedy); one rounding
  (Shown); elo.go comments; link request 404 = expired; pairing edits only on change.
- Rule: rated/capped status frozen once a session is posted final; later-resolved earlier sessions use the rest of
  the day's budget.
- Features: /help, /setup post_rules and log_channel, mod log + startup + API failure/recovery alerts, reminder edits
  (no pings, no DMs), /match create|set-score, game-server bans, /leaderboard pages + own place + IGN, /h2h,
  /history own, /settings, /forget-me, /transfer, modded-ROM auto results with a 24 h Dispute and form prefill,
  tournament check-in, drop, deadline reminders, friend codes on pairings, /profile extras, <t:…> timestamps,
  SIGHUP reload, /export CSV, rate-limit logging.
- Unsure / limits: modded results are looked up once, when the session is first posted (a report that reaches the
  server later only prefills the form). /forget-me can't remove messages already posted. Rollback is refused (mods
  told) when a later set was played; Swiss rollbacks only within the newest round. A transfer between two accounts
  that played each other leaves those sessions with the same account on both sides (never rated, as before).
