# ffcbot: the FFC Discord bot

Separate Go module (own `go.mod`, so the game server never links discordgo). It talks to the game server only
through the loopback bot API (`/api/ffc/bot/*`, FFC.md "Discord bot data") and keeps its state in its own Postgres
database. No privileged gateway intents; it cannot read chat.

## What it does (owner decisions, 2026-12-06)
- `/link <friend code>` (only in the links channel): the player gets, privately, a one-time friend code to add in game
  within 15 minutes; when the game server sees that friend added, the profile is linked. A public "✅ @user linked
  <name> (melonDS|DS)" follows (`announce_links`). One Discord account can link many profiles; a profile belongs to
  one account. `/unlink [friend_code]`. Mods: `/unlink-player @user [friend_code]`.
- Session reports (owner decision 2026-12-07): the game server only sees two friends connect and leave; every
  rematch in between is console to console. So each SESSION the server saw connect and end, between two linked
  players on different accounts and lasting at least 2 minutes (shorter ones are stored as skipped, never posted),
  is posted once in the battle channel of every configured server where both are members, pinging just those two.
  Buttons: **Report score** opens a form (My wins / Their wins / Draws, each 0-20, empty = 0, at least 1 battle) and
  **Didn't finish**; usable only by the two players (anyone else gets a private "not your match"). A player may
  re-submit until the session is final (latest counts). Same score from both -> final. One reports and the other is
  silent for 24 h -> that report counts. Different scores, or a score against Didn't finish -> the mod queue with
  "Use <A>'s score / Use <B>'s score / Void". Nobody reports in 7 days -> expired. Final posts collapse to one line:
  `🏆 @A won 3–2 vs @B (1 draw) · @A 1032 (+16) · @B 984 (−16) · #123`, a drawn session
  `🤝 @A 2–2 @B · …`, and `(unrated: daily limit)` when a cap applied.
- Elo: one rating per Discord account, start 1000, ONE update per session: whoever won more battles in the score wins
  the session (3-2 = one win); equal wins, including only draws, = a drawn session (0.5). K 40 for a player's first
  10 rated sessions, then 20. Daily caps per SERVER day (`rating_day`, default 06:00 America/New_York, DST-aware;
  a session belongs to the day it started): at most 3 rated sessions per pair and 20 per player; sessions over a cap
  are recorded (their battles count in the battle record) but unrated. "Didn't finish" = no change; never the same
  account on both sides. Mods can `/void <session>` up to 7 days after its result; ratings are replayed in session
  order, so a void can also free a cap.
- Leaderboard (`/leaderboard`, weekly post `weekly_post`: default Monday 13:00 America/New_York; the old `hour_utc`
  key alone still means that hour in UTC): Discord names as plain text (server nickname, else display name), rating
  and rated session W–L–D, players with 5+ rated sessions and one in the last 30 days.
- `/profile [@user]`: rating, leaderboard place, session W–L–D (rated), battle W–L–D (every confirmed battle), active
  playtime, season level and XP, last season's final level, in-game names.
- XP and levels (per SEASON; called "rank" in the code): playtime XP = 36 XP per active hour (1 XP per 100 s), at most 144 XP (4 hours) per
  server day (days = the game server's playtime rows); match XP per RATED session by its result: win 100, draw 30,
  loss 10 (the session winner is whoever won more battles; sessions over a daily cap, voided, expired or didn't
  finish give none, so match XP has the same daily limits as rating, and a void takes it back). Levels by season XP
  (config `rank_xp`, one table so it can be retuned after real data; default `DefaultRankXP` in ranks.go): Level 1 = 0
  (every linked player), 2 = 100, 3 = 225, 4 = 450, 5 = 900, 6 = 1,800, 7 = 3,600, 8 = 6,300, 9 = 11,700,
  10 = 21,500. Basis (owner 2026-12-07): Level 10 = "2 hours a day, every day, for the whole season": 72 XP of
  playtime + ~3 rated sessions at a 50% win rate (55 XP each) ≈ 237 XP a day x ~91 days ≈ 21,600 XP; players who win
  more get there earlier. Roles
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
- Mods (configured role, or Administrator): `/history @user`, `/void`, the mod-queue buttons, `/unlink-player`,
  `/stats` (bot activity in the last 7 days: link attempts, links, battle posts, score reports, settled, disputes,
  expired, voided; from the `bot_events` table, which stores what happened and when, never message content).
- `/code [ign]`: posts your linked friend code(s) (6+6 digits, no pings), with autocomplete of your in-game names.
- It leaves any server that is not in `guilds`, after a short note in that server's system channel.

## Main server and offshoots (owner, 2026-12-09)
- `guilds` in the config is the ALLOWLIST. Exactly one entry has `"main": true`: the main FFC server; the others are
  its offshoots. (Older configs: with no `main`, the first `trusted` guild is the main server, or the only guild
  when there is one; a warning is logged.) Channel ids and the mod role may be left out of the file: a server admin
  (Manage Server) sets them with `/setup` (links, battle, leaderboard, mod queue and tournament channels, mod role,
  weekly leaderboard scope); they are stored in `guild_settings` and win over the file.
- Ratings, XP, levels and the battle record are combined across all servers (one per Discord account). Level roles
  are given in every approved server the player is in.
- Battle reports: ALWAYS posted in the main server's battle channel, which is the only copy that pings the two
  players; every offshoot (with a battle channel) where at least one of them is a member gets an identical copy
  (mentions rendered, same working buttons, edited together) that pings nobody. Edits never ping.
- Disputes go to the main server's mod queue only, and only main-server mods (mod role or Administrator) can settle
  them, `/void`, `/unlink-player` and `/history`. Offshoot mods are told results are handled in the main server.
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
  server's mod queue like any other. The tournament's own mods can still `/tournament set-result` and `forfeit`.
- `/tournament create name format best_of rated [signup_deadline] [round_hours] [swiss_rounds] [seeding] [bracket_reset]`:
  format `double_elimination` or `swiss`; best of 1, 3 or 5; `rated` = whether sets count for Elo (rated sets are
  OUTSIDE the daily caps and don't use them up; unrated sets change no Elo and give no match XP, their battles still
  count in the battle record); sign-up deadline `YYYY-MM-DD HH:MM` Eastern; `round_hours` = time to play each set
  (0 = none); Swiss rounds default ceil(log2 players); seeding by Elo (default) or random; `bracket_reset` (off by
  default) replays the grand final when the losers-bracket player wins it.
- Players: `/tournament join`, `/tournament leave` (before the start), `/tournament bracket` (anyone).
- Mods: `/tournament start` (seeds, posts the bracket and the pairings), `/tournament forfeit @player` (drops the
  player: every remaining set is lost), `/tournament set-result match a_wins b_wins` (match = #n on the bracket;
  a_wins = the first-listed player), `/tournament next-round` (Swiss; also automatic when a round is complete),
  `/tournament cancel`.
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
  losers drop in reverse order to avoid early rematches), one grand final (optional reset). Swiss: pair by points then
  Elo, no rematches while avoidable, a bye (= a win) to the lowest-ranked player without one, standings by points then
  Buchholz (sum of opponents' points) then Elo; the leader after the last round wins.
- The bracket/standings are one message in the tournament channel, edited in place (code block, older rounds cut
  past 2000 characters). The winner gets the "FFC Champion" role in that server; it MOVES: the previous holder loses
  it. Keep the bot's role above it (like the level roles). An announcement is posted.
- Tables: `tournaments`, `tournament_players`, `tournament_matches`, `guild_settings`; `matches.t_id/t_key/t_rated`
  link a session to its set. All created by the idempotent schema on start.
- Not yet: more than one tournament per server at a time, cross-server tournaments, double-elimination drop-out
  mid-bracket other than forfeit, editing a decided set (mods: void the session or set-result before it's decided).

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
double elimination incl. byes/reset/forfeits, Swiss pairing and Buchholz, set decisions, deadlines). Store test:
`FFCBOT_TEST_PG=postgres://user:pass@host:port/throwawaydb go test -run Store ./...` (wipes that database's tables).
