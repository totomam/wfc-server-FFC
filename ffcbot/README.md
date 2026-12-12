# ffcbot: the FFC Discord bot

Separate Go module (own `go.mod`, so the game server never links discordgo). It talks to the game server only
through the loopback bot API (`/api/ffc/bot/*`, FFC.md "Discord bot data") and keeps its state in its own Postgres
database. No privileged gateway intents; it cannot read chat.

## What it does (owner decisions, 2026-12-06)
- `/link <friend code>` (only in the links channel): the player gets, privately, a one-time friend code to add in game
  within 15 minutes; when the game server sees that friend added, the profile is linked. A public "✅ @user linked
  <name> (melonDS|DS)" follows (`announce_links`). One Discord account can link many profiles; a profile belongs to
  one account. `/unlink [friend_code]`. Mods: `/mod unlink-player @user [friend_code]`.
- Session reports (owner decision 2026-12-07): the game server only sees two friends connect and leave; every
  rematch in between is console to console. So each SESSION the server saw connect and end, between two linked
  players on different accounts and lasting at least 2 minutes (shorter ones are stored as skipped, never posted),
  is posted once in the battle channel of every configured server where both are members, pinging just those two.
  Buttons: **Report score** opens a form (My wins / Their wins / Draws, each 0-20, empty = 0, at least 1 battle) and
  **Didn't finish**; usable only by the two players (anyone else gets a private "not your match"). A player may
  re-submit until the session is final (latest counts). Same score from both -> final. One reports and the other is
  silent for 24 h -> that report counts (48 h, batch 16, when the silent player isn't in the main server). Different scores, or a score against Didn't finish -> (batch 16) a private Fix mine / Send to mods prompt; the mod queue with
  "Use <A>'s score / Use <B>'s score / Void". Nobody reports in 7 days -> expired. Final posts collapse to one line:
  `🏆 @A won 3–2 vs @B (1 draw) · @A 1032 (+16) · @B 984 (−16) · #123`, a drawn session
  `🤝 @A 2–2 @B · …`, and (batch 16) "(didn't count for rating: you two already played 3 matches that counted today)" when a cap applied.
- Elo: one rating per Discord account, start 1000, ONE update per session: whoever won more battles in the score wins
  the session (3-2 = one win); equal wins, including only draws, = a drawn session (0.5). K 40 for a player's first
  10 rated sessions, then 20. Daily caps per SERVER day (`rating_day`, default 06:00 America/New_York, DST-aware;
  a session belongs to the day it started): at most 3 rated sessions per pair and 20 per player; sessions over a cap
  are recorded (their battles count in the battle record) but unrated. "Didn't finish" = no change; never the same
  account on both sides. Mods can `/match void <session>` up to 7 days after its result; ratings are replayed in session
  order, so a void can also free a cap.
- Leaderboard (`/leaderboard`, weekly post `weekly_post`: default Monday 13:00 America/New_York; the old `hour_utc`
  key alone still means that hour in UTC): Discord names as plain text (server nickname, else display name), rating
  and rated session W–L–D, players with 5+ rated sessions and one in the last 30 days.
- `/profile [@user]`: rating, leaderboard place, session W–L–D (rated), battle W–L–D (every confirmed battle), active
  playtime, season level and XP, last season's final level, in-game names.
- XP and levels (per SEASON; called "rank" in the code): playtime XP = 36 XP per active hour (1 XP per 100 s), at most 144 XP (4 hours) per
  server day (days = the game server's playtime rows); match XP per RATED session: 50, the same for a win, draw
  or loss (batch 16, owner 2026-12-12: "give everyone the same amount"; was win 100, draw 30, loss 10. Sessions over a daily cap, voided, expired or didn't
  finish give none, so match XP has the same daily limits as rating, and a void takes it back). Levels by season XP
  (config `rank_xp`, one table so it can be retuned after real data; default `DefaultRankXP` in ranks.go): Level 1 = 0
  (every linked player), 2 = 100, 3 = 225, 4 = 450, 5 = 900, 6 = 1,800, 7 = 3,600, 8 = 6,300, 9 = 11,700,
  10 = 21,500. Basis (owner 2026-12-07): Level 10 = "2 hours a day, every day, for the whole season" at the old match
  XP (72 XP of playtime + ~3 rated sessions at a 50% win rate, 55 XP each, ≈ 237 XP a day x ~91 days ≈ 21,600 XP).
  Batch 16 kept the thresholds with the new match XP (the same day is 222 XP, ≈ 20,200 a season: Level 9, just short of 10); they get
  retuned after Season 1. XP is recomputed from the stored sessions every time, so the new values apply to the whole
  current season at once (past seasons' saved final levels don't change). Roles
  "FFC Level 1" .. "FFC Level 10" are created under the bot's role, ordered so Level 10 is highest; each linked member
  holds exactly their current level's role (checked every 15 min). Existing roles are renamed in place (e.g. "FFC Rank N" ->
  "FFC Level N"), so members keep them; the bot only ever deletes roles of the first level system by their stored
  id, never by name.
- Seasons: quarters starting Jan 1, Apr 1, Jul 1, Oct 1 at the server day's reset (06:00 America/New_York),
  except Season 1, which runs from launch to `seasons.first_season_end` (default 2027-04-01: the Jan 1 2027 reset
  is skipped once). At a season start XP and ranks go back to 0 / Rank 1, roles follow right away, and the bot posts
  "Season N ended — final ranks" (top 10 by season XP, Discord names as text) in the leaderboard channel; each
  player's final XP and rank are kept (`season_results`). `/profile` shows the current rank, season XP, XP to the
  next rank and last season's final rank. Elo is not reset by seasons.
- Mods (configured role, or Administrator): `/profile @user` (their last matches, privately), `/match void`, the mod-queue buttons, `/mod unlink-player`,
  `/mod stats` (bot activity in the last 7 days: link attempts, links, battle posts, score reports, settled, disputes,
  expired, voided; from the `bot_events` table, which stores what happened and when, never message content).
- `/code [ign]`: posts your linked friend code(s) (6+6 digits, no pings), with autocomplete of your in-game names.
- It leaves any server that is not in `guilds`, after a short note in that server's system channel.

## Main server and offshoots (owner, 2026-12-09)
- `guilds` in the config is the ALLOWLIST. Exactly one entry has `"main": true`: the main FFC server; the others are
  its offshoots. (Older configs: with no `main`, the first `trusted` guild is the main server, or the only guild
  when there is one; a warning is logged.) Channel ids and the mod role may be left out of the file: a server admin
  (Manage Server) sets them with `/setup` (links, battle, leaderboard, mod queue, tournament and mod log channels, mod
  role, weekly leaderboard scope; `post_rules` posts and pins the rules); they are stored in `guild_settings` and win over the file.
- Ratings, XP, levels and the battle record are combined across all servers (one per Discord account). Level roles
  are given in every approved server the player is in.
- Battle reports: ALWAYS posted in the main server's battle channel, which is the only copy that pings the two
  players; every offshoot (with a battle channel) where at least one of them is a member gets an identical copy
  (mentions rendered, same working buttons, edited together) that pings nobody. Edits never ping.
- Disputes go to the main server's mod queue only, and only main-server mods (mod role or Administrator) can settle
  them, `/match void`, `/mod unlink-player`, someone else's match list in `/profile` and the restore reviews (`/restore`).
  Offshoot mods are told results are handled in the main server.
- `/link` in an offshoot adds a line that reports appear there and in the main server; `main_invite_url` (optional,
  a discord.gg / discord.com/invite link) is shown with it for players not in the main server yet.
- `/leaderboard` is global with that server's nicknames; `scope:This server` keeps only its members. Weekly post per
  server: `weekly_scope` "global" or "server" (config or `/setup`; default global in the main server, server-only in
  offshoots).

## Tournaments (owner, 2026-12-09)
- One server per tournament, one active (sign-ups or running) tournament per server. Only members with a linked
  profile can join. Run by that server's mods (its mod role, Manage Server or Administrator), in the main server or any
  offshoot. Pairings and the bracket stay in that server's tournament channel; the set itself is decided by the normal
  battle report (labelled "Tournament match: <name> (<server>) …"), and disputes of tournament matches go to the main
  server's mod queue like any other. The tournament's own mods can still `/tournament-admin set-result` and `forfeit`.
- `/tournament-admin create name format best_of [signup_deadline] [round_hours] [swiss_rounds] [seeding] [bracket_reset]`:
  format `double_elimination`, `swiss` or `round_robin` (batch 14, below); best of 1, 3 or 5; tournament sets never count for Elo (owner 2026-12-09:
  no `rated` option; they change no Elo and give no match XP, their battles still count in the battle record); sign-up deadline `YYYY-MM-DD HH:MM` Eastern; `round_hours` = time to play each set
  (0 = none); Swiss rounds default ceil(log2 players); seeding by Elo (default) or random; `bracket_reset` (off by
  default) replays the grand final when the losers-bracket player wins it.
- Players: `/tournament join`, `/tournament leave` (before the start), `/tournament bracket` (anyone).
- Mods: `/tournament-admin start` (seeds, posts the bracket and the pairings), `/tournament-admin forfeit @player` (drops the
  player: every remaining set is lost), `/tournament-admin set-result match a_wins b_wins` (match = #n on the bracket;
  a_wins = the first-listed player; it must be a score the set can end on: the winner has exactly 1/2/3 wins in a
  Bo1/3/5 and the other fewer, so 2–2 or 3–0 in a Bo3 is refused; a mod's result replaces a forfeit), `/tournament-admin next-round` (Swiss; also automatic when a round is complete),
  `/tournament-admin cancel`.
- Playing: each set gets a pairing post in the tournament channel (else the battle channel) pinging both players,
  with a deadline when `round_hours` is set and a Ready button. A battle session between the two (either host)
  after the set opened is that set's session: its battle post says "Tournament match: <name> · <round> · match n
  (Bo3)". When its report is final (agreed, 24 h rule or a mod), its battle wins are ADDED to the set (draws don't
  count); first to 2 (Bo3) / 3 (Bo5) / 1 (Bo1) takes the set. Short of that, the set stays open and the next session
  between them counts ("play on"), or a mod sets the result. A disputed session blocks the set until a mod resolves
  it; a voided, expired or didn't-finish session leaves it open.
- Deadline passed, no session in progress: if exactly one player pressed Ready, that player advances (forfeit);
  otherwise the set is posted once to the mod queue for set-result/forfeit.
- Double elimination: winners and losers brackets (standard seeding, byes for fields that aren't a power of two;
  losers drop in the order with the fewest possible early rematches: reversed, or halves/quarters swapped), one grand final (optional reset). Swiss: pair by points then
  Elo, no rematches while avoidable, a bye (= a win) to the lowest-ranked player without one, standings by points then
  Buchholz (sum of opponents' points) then Elo; the leader after the last round wins.
- The bracket/standings are one message in the tournament channel, edited in place (code block, older rounds cut
  past 2000 characters). The winner gets the "FFC Champion" role in that server; it MOVES: the previous holder loses
  it. Keep the bot's role above it (like the level roles). An announcement is posted.
- Tables: `tournaments`, `tournament_players`, `tournament_matches`, `guild_settings`; `matches.t_id/t_key/t_rated`
  link a session to its set. All created by the idempotent schema on start.
- Not yet: more than one tournament per server at a time, cross-server tournaments. (Changed in v2, below: sets
  take several sessions, decided sets can be corrected, check-in, `/tournament drop`, reminders.)

## v2 (owner "Do all", 2026-12-09): fixes, rules and features
No DMs anywhere; every reminder is an edit of an existing post (edits never ping).

Rules and fixes
- Tournament sets: the player with MORE battle wins takes the set once they have the required wins (a Bo1 session
  of 2–1 decides it). An exact tie at or past the required wins (e.g. 2–2 in a Bo3) stays open, is flagged once to
  the mods and keeps adding up the next sessions. Several sessions count for one set, also while an earlier one is
  still being reported: the set's score is recomputed from all its final sessions in session order, up to the one
  that decides it. A void (or a mod score change) of a session of a decided set recomputes it; if no later set that
  depends on it was played, the bracket rolls back and re-resolves (old pairing posts say they changed), else the
  mods are told. Mods correct a decided set with `/tournament-admin set-result` under the same rule.
- Reports: once the 24 h window has passed, the first player's report is final even if the bot's minute tick hasn't
  run yet (a late second answer is refused); answers after the 7-day expiry are refused.
- Rated status is FROZEN when a session is posted as final: a later void or a late-resolved earlier session can't
  turn a posted rated session unrated (or the other way). A session resolved later (say a dispute from the morning
  settled in the evening) counts against what is LEFT of that server day's caps after the frozen rated sessions.
  Numbers (Elo deltas) may still move on a replay; the rated/capped label doesn't.
- Battle polling: the poll cursor moves only after a battle is stored; a failed post is retried every tick
  (`posted` column). Each session in the tick has its own timeout. A failed rating replay is retried each tick.
- Tournaments never change Elo and give no match XP (owner 2026-12-09); their sessions are labelled "(tournament match: ratings don't change)". Labels (batch 16 wording): that one, "(didn't count for rating: …)" with the cap, "(ratings update in a minute)" (replay not done yet).
- Level roles: failures are retried, members who rejoin are re-checked (full check hourly), roles are applied at
  4/s. The weekly post saves its "last sent" only after it was sent (per server). `/mod stats` needs main-server mod.
  Ratings are shown rounded the same way everywhere. Text cuts never split a character. A 404 on a link request
  marks it expired. Pairing posts are edited only when their text changes.

Reminders and the mod log
- Battle posts: ~18 h after a one-sided report (6 h before it counts) and 3 days after the session with no report,
  the post gets a reminder line naming the players as text, no ping (batch 16: `/settings reminders` was cut).
- Disputes open for 48 h get one reminder line in the mod queue.
- Tournaments: pairing posts show both friend codes and get a reminder line at half the play time and 1 h before
  the deadline. Optional check-in: `/tournament-admin create … check_in_minutes:N`; `/tournament-admin start` then opens
  check-in (one post pinging the signed-up players, a **Check in** button); it starts by itself when the time is up
  with the players who checked in (fewer than 2 = cancelled), or early with a second `/tournament-admin start`.
  `/tournament drop`: a player leaves (before the start) or forfeits the rest (after).
- Mod log (`log_channel`, config or `/setup`): every mod action (voids, mod-queue decisions, set-result, forfeits,
  /match, /mod transfer, /mod unlink-player, /mod export, setup changes), forget-me requests, season rollovers, new game-server
  bans; in the main server also the bot's start (with its version) and a game-server API/poll failure lasting over
  5 minutes, then its recovery.

New commands
- `/help` (private), `/setup post_rules` (rules post, pinned when the bot may).
- `/leaderboard [page]` (25 a page; "You are #k"); names show "DiscordName (in-game name)" when they differ.
- `/h2h @player` (sessions W–L–D, battles, rated count). (`/history` was folded into `/profile` in batch 16.)
- `/profile`: also win/loss streak (2+), best rating, rival (most-played opponent) and past seasons' levels.
- `/settings hide_from_leaderboard` (batch 16: `reminders` cut).
- `/forget-me` (with a confirm button): unlinks every profile through the game-server API, replaces the account
  in past sessions with a "(deleted player)" stand-in (opponents keep their results), deletes ratings, levels,
  settings and season results, removes level/champion roles, replays ratings and logs it (not the reason).
- Main-server mods: `/mod transfer old new` (batch 16: confirm button first; moves the profile links through the API, rewrites sessions, tournament
  rows, settings, season results; replays; moves the champion role), `/mod export` (two CSV files: ratings and sessions,
  Discord ids only), `/match create @a @b a_wins b_wins [draws] [time]` (a session the server didn't see; negative id)
  and `/match set-score session a_wins b_wins [draws]` (also corrects a final one; ratings replayed).
- Game-server bans: banned players (an active ban on any linked profile) are hidden from leaderboards, their
  sessions are stored as skipped ("banned"), they can't join tournaments and lose level and champion roles.
- Modded ROM results: when the game server has confirmed modded-ROM battle reports (both consoles agreed) for a
  session's two profiles in its time, the bot finalises the session with that score at once (no player answer
  needed). Either player can **Dispute** it for 24 h (then it goes to the mod queue, the modded score shown as one
  side: "Keep the modded result" or Void). The score form is prefilled from it when it exists.
- SIGHUP reloads the config file (guilds, invite URL, announce_links, weekly post); new guilds' commands are
  registered, servers no longer listed are left. Discord rate limits are logged.

Database (idempotent, on start): `matches` + posted (existing rows true), skip_reason, frozen, reminder,
reminder_named, disputed_at (backfilled for open disputes), disputed_by, modq_reminded, auto_window_done;
`member_settings`; `guild_settings.log_channel`; `tournaments` + check_in_minutes, checkin_ends, checkin_channel,
checkin_msg; `tournament_players.checked_in`; `tournament_matches` + remind_half, remind_hour, msg_hash,
tie_flagged. Needs the game server's v2 bot API (`banned`, `transfer`, `results`, `banned`/`ign` fields): install
the server first.

Privacy: `/forget-me` deletes what the bot holds about a member except anonymous session rows (the opponent's
result stays, with a "(deleted player)" stand-in that is not linked to the account). Batch 16: the bot then edits
every post it keeps ids of (battle and mod-queue posts of their matches, bracket, pairing and check-in posts of
their tournaments) to show "(deleted player)", one edit every 1.1 s; posts without stored ids (the ✅ link post,
champion announcements, the mod log) stay as they are and mods can delete those by hand. The game server's own records (battles, playtime) follow its
privacy page.

## Restore reviews (batch 13)
When the game server's restore page (`/ffc/restore_fc`) finds more than one fresh profile under the typed name, it
keeps the attempt as a pending review and gives the player an R-code (e.g. `R-12`) to post in the Discord (wwfc
FFC.md "Self-service restore: mod review"). Main-server mods (mod role or Administrator: the same gate as disputes,
`/match void` and `/mod unlink-player`) handle them here, without the admin secret:
- `/restore list`: the pending reviews, newest first (up to 25): the R-code, the name and friend code the player
  typed, and per candidate the throwaway profile id, its current in-game name, profile creation time, first and last
  day with recorded playtime, battle sessions, and whether it has played matches (then it can't be picked). Never an IP.
- `/restore resolve ref:R-12 profile:<id>`: a confirm button first, with the reminder "Confirm this
  player really owns the friend code before resolving (ask them something only the owner would know, or check with
  their friends). Resolving moves the old friend code onto this profile." Only the mod who asked can press it.
- `/restore dismiss ref:R-12`: closes the review without restoring anything. `/restore undo ref:R-12`: (confirm button) undoes the restore
  that review made, never forced: if the player has played or saved data since, the server refuses and an admin
  decides (admin undo with force).
Every check is the game server's, the same code as the admin route (wwfc api/ffc_bot_restore.go). All replies are
ephemeral; every resolve, dismiss and undo is posted in the main mod log with the R-code only (no friend code, no
candidates). The server records the acting mod as `by: discord:<id>` in its events. No "new review" note in the mod
log: the bot reads no game-server events (that would be a new poll). No bot database change; needs the game server
with the batch 13 bot routes (install it first; an older server answers 404 and the commands say it doesn't offer
restore reviews yet).

## Batch 14: help commands, live status, inactivity, integrity summary, watchdog
- `/error code:<n>`: fix steps for an error code, from the table in `errorcodes.go` (`ErrorTable`, the one place mods
  edit; each row notes its source, "unverified" when there is none). Narrowest matching range wins. Covers 60000 and
  60xxx (restore page `http://66.42.113.101/ffc/restore_fc`, or a mod for a new profile), 20100-20103/20110 and other
  20xxx (DNS / can't reach the server), 23502 and 23xxx (timed out / busy), 24xxx-25xxx, 50xxx-54xxx (Wi-Fi; the real
  DS needs an Open or WEP network), 80430, 80431, 86420, other 86xxx (NAT negotiation) and 8xxxx (matchmaking), 31xxx/
  32xxx (unverified), and 3DS 003-xxxx. Unknown codes get a generic reply with the Discord invite. No live lookups.
  Public reply (help text), no pings. DNS-related answers add our DNS value.
- `/dns`: our DNS (config `dns_ip`; unset = "ask a mod") and tips: Primary = Secondary, Open/WEP only on a real DS,
  3DS "Nintendo DS Connections", hotspot power saving off, melonDS and Delta notes. Public reply.
- Live status: every 60 s the bot reads the game server's counts (wwfc `GET /api/ffc/bot/status`; an older server
  without it: the public `/api/ffc/online` + `/api/ffc/health`, no rooms/uptime) and sets its presence to
  "5 online · 2 battling" (only when the text changes). `/setup status_channel:#channel` (main server, Manage Server)
  keeps ONE embed there: players online, in battle, rooms, server version, OK/uptime. It is edited in place and only
  when something shown changes (uptime is shown in hours/days); a new message only when none exists or it was
  deleted. Stored in `meta` (`status_channel:<guild>`, `status_msg:<guild>`); no schema change.
- Leaderboard inactivity: no rated session in `leaderboard_inactive_days` (default 30) = off `/leaderboard` and the
  weekly post; the rating is kept and the next rated session brings the player back. `/profile` still shows them,
  marked inactive. The optional `rating_decay` was removed in batch 16 (owner;
  it was pending and off): a rating never changes without a session.
- Season rating: removed in batch 16 before it went live (owner). The all-time Elo is the single rating; seasons
  still drive levels and XP.
- Weekly integrity summary in the main server's mod log, at the `weekly_post` time (Monday 13:00 New York when the
  weekly post is off), over sessions started in the last 7 days: pairs with many sessions together, one-sided pair
  records, players mostly against one opponent, report bursts (sessions first reported within a short time). Counts
  only, mentions that never ping, at most 5 rows per section. Config `integrity_summary` (all optional):
  `enabled` (true), `pair_sessions` 12, `one_sided_min` 6, `one_sided_pct` 90, `focus_min` 10, `focus_pct` 75,
  `burst_count` 6, `burst_minutes` 30. Sent once a week (`meta integrity_last`).
- Watchdog: no heartbeat ACK and no gateway event for `watchdog_minutes` (default 5) = log line and exit status 3;
  `deploy/ffcbot.service` has `Restart=on-failure` (`RestartSec=10`), which covers it.
- Config keys (all optional): `dns_ip`, `leaderboard_inactive_days`, `integrity_summary`,
  `watchdog_minutes`. No bot database migration. Needs wwfc with `GET /api/ffc/bot/status` for rooms and uptime
  (install wwfc first; without it the bot falls back to the public counts).

## Tournaments, batch 14 (owner, 2026-12-12)
- No-show auto-forfeit: `/tournament-admin create … noshow_minutes:N` (0 = off, the default). N minutes after a set opens,
  if exactly one player pressed **Ready**, the other forfeits; the pairing post is edited (no pings) and the mod log
  gets a line. If neither pressed it (double no-show), the set is flagged once to the mod queue and shown on the
  post, never decided automatically. Nothing happens once a session between them is attached or being reported.
  A mod undoes it with `/tournament-admin set-result` (the forfeit mark goes). Open pairing posts say "Press Ready by …"
  only when the option is on.
- Round robin (`format:Round robin`): everyone plays everyone once, scheduled at the start by the circle (Berger)
  method over the seeds; an odd field gets one bye a round (one per player, no points). Rounds open one at a time
  like Swiss (`/tournament-admin next-round` works too). Standings: points, then head-to-head among the players tied on
  points, then game difference (battle wins minus losses; a forfeit counts 0–0), then Elo at the start, then the
  Discord id. Corrections are never blocked by later rounds (results don't change the schedule). The champion is
  the best-placed player who didn't drop. Not built: pools followed by a double-elimination playoff.
- `/tournament bracket` answers with an embed (one field per round, the winner in bold, standings for Swiss and
  round robin; the oldest rounds are left out to stay within Discord's limits) because the code block wraps badly on
  phones. The bracket post in the tournament channel is unchanged. No web server, no image.
- Rules settled by the edge-case tests: Swiss gives the bye to the lowest-ranked player (points, then Elo) without
  one; when no rematch-free pairing is left it allows the rematch rather than extra byes; Buchholz is a plain sum (a
  bye adds nothing, a dropped opponent's points count; no OMW%, so no floor or division); everyone tied falls back to
  the Discord id, and the same state always gives the same pairings. A player who dropped can't be the Swiss (or
  round robin) champion. Late entries are not supported. Double elimination: losers drop into the losers bracket in
  the order with the fewest possible early rematches; byes are only ever decided automatically (never a playable set
  or a grand-final slot), at most one free losers round per player; the reset only when the losers-bracket player
  wins the grand final, and the champion role goes to the last set's winner. A correction after a later set was
  played is refused (correct the newest first); later sets decided by a bye, an unneeded reset or a drop forfeit are
  re-resolved instead. `/tournament-admin set-result` takes only scores a set can end on (winner exactly 1/2/3 wins in a
  Bo1/3/5, the other fewer).
- Database (idempotent, on start): `tournaments.noshow_minutes`, `tournament_matches.noshow_flagged`.
## Ownership checks (batch 14)
The game server issues a one-time "friend bot" friend code (wwfc FFC.md "Ownership checks"): the player adds it to the
friend roster in the game and connects; the DS's friend sync at login tells the server which profile added it. The
friend never comes online; it can be deleted afterwards. Codes last 10 minutes. Everything is on the game server
(`owner_check/*` bot routes); no bot database change. No DMs.
- `/restore check ref:R-12 profile:<candidate> player:@user` (main-server mods): posts the steps in the
  channel where the mod runs it, pinging only that player, with the R-code and the code (never the candidate profile
  or the typed friend code), and edits that post as the check moves. Mod log: "started an ownership check" with the
  R-code and the two mentions. `/restore list` shows each candidate's checks; the resolve prompt shows the latest.
  - ✅ **added the check code**: that candidate's console added the code after it was shown to the player.
  - 📶 **connected**: that candidate's console logged in during the 10 minutes. A console stuck in error 60000 can
    only show this (it never reaches the friend sync). Weaker: any connect of that console counts, whoever is behind
    it, and stuck players retry often. "its save asked for the typed friend code's profile" adds weight (an edited
    save can fake it).
  - Neither proves who owns the OLD friend code: a check shows which console the Discord player controls. Someone who
    filed the restore from their own console passes a check on their own candidate. Keep confirming the code itself
    (the confirm reminder stands).
- A linked profile needs no check of its own: `/link`'s challenge already proved the console.
- If the bot restarts during a check, the post stops updating; `/restore list` still shows the result. An older
  game server answers 404 and the command says it needs its batch 14 update.

## Batch 16 (owner "All of it", 2026-12-12)
Commands (bulk-overwritten in every server on start and on SIGHUP, so removed commands disappear from Discord):
- Players: `/link`, `/code`, `/unlink`, `/profile [user]`, `/leaderboard [scope] [page]`, `/h2h user [vs]`, `/reports`,
  `/settings hide_from_leaderboard`, `/forget-me`, `/help [topic]`, `/error`, `/dns`, `/tournament join|leave|drop|bracket`.
- Mods (hidden from regular members with DefaultMemberPermissions Manage Messages; /setup Manage Server; server
  admins can change who sees them under Server Settings > Integrations, and the bot's own checks stay the real gate,
  so a mod-role member without Manage Messages needs that override to see them): `/match create|set-score|void`,
  `/mod unlink-player|transfer|export|stats`, `/restore list|resolve|dismiss|undo|check`,
  `/tournament-admin create|start|forfeit|set-result|next-round|cancel`, `/setup`.
- Gone: `/void`, `/history` (folded into `/profile`), `/transfer`, `/export`, `/stats`, `/unlink-player`,
  `/restore-reviews`, `/restore-review`, `/settings reminders`, `/leaderboard rating:`. `/h2h vs` stays: it is the
  only way to see two other players' record.
Reports
- Once one player reported, the post has "✅ Agree: <their score>" (one press for the other player). An answer that
  doesn't match the other's gets a private note with the difference, **Fix mine** (the form again) and **Send to
  mods**. Auto-dispute only when both stand by different answers (an answer given while the other's different
  answer is on record counts as confirmed) or when the window ends with a mismatch. The one-sided window is 48 h when
  the silent player wasn't in the main server at the first answer. Frozen rated status and late-answer refusal as
  before.
- Players only in offshoots (never pinged) see "You have N reports waiting" with links in `/profile`, `/link`, `/code`
  (privately) and `/reports`.
- Mods can't decide matches or tournament sets they played in (`/match`, mod-queue buttons, `/tournament-admin
  set-result`; `forfeit` while they still play in that tournament).
- `/mod transfer` has a confirm button (only the asking mod) and logs the undo: the same command the other way round
  when the new account had no profile or match before; otherwise "no simple undo".
Other fixes
- Commands that call the game API defer first; `/profile` says "Playtime: unavailable" instead of failing, and
  "Playtime: private" to others for a player hidden from the leaderboard.
- `/link` step 3 matches `announce_links` and the links channel; no `<#>` without a battle channel.
- The last known ban list is kept in meta (`banned_discord`) and used while the game server doesn't answer.
- The season-end top 10 uses the leaderboard filter (no banned, hidden or deleted players), skips servers without
  a leaderboard channel, retries failed posts every 10 min for 24 h (meta `season_posts_pending`, `season_post:<guild>`).
- `/setup` warns when the main server lacks a mod log or mod queue channel; the startup journal line says so.
- Per-user cooldowns: one public answer per 10 s per command (`/code`, `/dns`, `/error`, `/profile`,
  `/leaderboard`, `/h2h`), in memory.
- Integrity summary: also disputes per player and who loses them (`dispute_min`, default 2).
- `/help` is a short index; `/help topic:` shows linking, battles and reports, rating and levels, tournaments,
  connection help, your data, and (mods only) for mods.
- Plain words: "match" instead of session in player texts; "didn't count for rating: you two already played 3
  matches that counted today" (the replay stores which cap: `cap_kind`).
- Removed: the season rating and peak (all-time Elo is the single rating), `rating_decay`.
- XP: 50 per rated match, whatever the result (was win 100, draw 30, loss 10); thresholds kept until Season 1 ends. Season XP is
  recomputed from the stored matches, so current-season levels move at the next level sync after the install.
- Config: `restore_url` (optional; default `http://66.42.113.101/ffc/restore_fc`). `rating_decay` is no longer
  accepted (a config that has it fails `-check`; remove the key).
Database (idempotent, on start): `matches.confirm_a`, `matches.confirm_b`, `matches.long_window` (boolean, default
false), `matches.cap_kind` (text, default ''). No wwfc change.

## Install (ops, on ffc-wfc)
1. Game server: release with the server part, then in `/opt/wfc/config.xml`
   `<discordBot><enabled>true</enabled><apiKeyPath>/etc/ffc/bot-api-key</apiKeyPath></discordBot>` and
   `sudo sh -c 'umask 077; openssl rand -hex 32 > /etc/ffc/bot-api-key'`;
   `sudo chown root:wwfc /etc/ffc/bot-api-key; sudo chmod 640 /etc/ffc/bot-api-key; sudo chmod 750 /etc/ffc; sudo chgrp wwfc /etc/ffc`
   (wwfc reads the key; the bot gets it through LoadCredential), restart wwfc at a quiet time.
2. Database: `sudo -u postgres createuser ffcbot && sudo -u postgres createdb -O ffcbot ffcbot` (peer auth over the
   Unix socket, no password; the bot user cannot reach the game database).
3. User + binary: `sudo useradd --system --no-create-home --shell /usr/sbin/nologin ffcbot`;
   `cd ffcbot && go build -trimpath -o ffcbot . && sudo install -D -o root -g root -m 755 ffcbot /opt/ffcbot/ffcbot`.
4. Config: `sudo install -o root -g ffcbot -m 640 ffcbot.example.json /etc/ffc/ffcbot.json` (edit ids; the example
   holds the owner's TEST server). The token stays root-only at `/etc/ffc/discord-token` (LoadCredential).
5. Check without connecting to Discord:
   `sudo systemd-run --pipe --wait -p User=ffcbot -p LoadCredential=discord-token:/etc/ffc/discord-token -p LoadCredential=bot-api-key:/etc/ffc/bot-api-key /opt/ffcbot/ffcbot -check`
6. `sudo install -m 644 ../deploy/ffcbot.service /etc/systemd/system/ && sudo systemctl daemon-reload && sudo systemctl enable --now ffcbot`;
   `journalctl -u ffcbot -f`.
Rollback: `sudo systemctl disable --now ffcbot`; set `<enabled>false</enabled>` and restart wwfc (tables stay, unused).

## Tests
`go test ./...` (unit: score form/claims, report state machine, per-session Elo with draws and the pair/player caps,
server day incl. DST dates, weekly post zone, levels, permissions, rendering, config, main/offshoot posting and permissions,
double elimination incl. byes/reset/forfeits, Swiss pairing and Buchholz, set decisions, deadlines; v2: late and
expired answers, modded results and disputes, reminders, frozen caps, set recompute and rollback, bounded Swiss
pairing, check-in, leaderboard pages, head-to-head, profile extras, CSV export; batch 14: error table and lookups,
/error and /dns public no-ping replies, config keys, inactivity window, integrity
flags, watchdog detection, status embed edited in place / re-posted when deleted / main server only; no-show actions
and tick, round robin schedule/standings/drops, the bracket embed's limits, Swiss and double-elimination edge cases;
batch 16: mismatch flow and ✅ Agree, cap kinds, cooldowns, help topics, the command list, deferred
answers, waiting reports and the 48 h window, forget-me re-render, transfer confirm, season-end posts, ban fallback,
own-match refusals (most against a fake Discord and game server; the database ones need FFCBOT_TEST_PG);
restore reviews against a fake game
server and a fake Discord: main-server-mod gate, confirm buttons, ephemeral replies, mod log without friend codes or
candidates, no DMs; ownership checks: mod-only Check edited in place until verified or expired, with
nothing mod-only in the public post, checks in the review list and resolve prompt, no DMs). Store tests:
`FFCBOT_TEST_PG=postgres://user:pass@host:port/throwawaydb go test -run Postgres ./...` (wipes that database's tables).
