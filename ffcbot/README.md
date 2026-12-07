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
- It leaves any server that is not in `guilds`.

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
server day incl. DST dates, weekly post zone, levels, permissions, rendering, config). Store test:
`FFCBOT_TEST_PG=postgres://user:pass@host:port/throwawaydb go test -run Store ./...` (wipes that database's tables).
