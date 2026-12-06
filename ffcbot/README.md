# ffcbot: the FFC Discord bot

Separate Go module (own `go.mod`, so the game server never links discordgo). It talks to the game server only
through the loopback bot API (`/api/ffc/bot/*`, FFC.md "Discord bot data") and keeps its state in its own Postgres
database. No privileged gateway intents; it cannot read chat.

## What it does (owner decisions, 2026-12-06)
- `/link <friend code>` (only in the links channel): the player gets, privately, a one-time friend code to add in game
  within 15 minutes; when the game server sees that friend added, the profile is linked. A public "✅ @user linked
  <name> (melonDS|DS)" follows (`announce_links`). One Discord account can link many profiles; a profile belongs to
  one account. `/unlink [friend_code]`. Mods: `/unlink-player @user [friend_code]`.
- Battle reports: each battle the server saw connect and end, between two linked players on different accounts, is
  posted in the battle channel of every configured server where both are members, pinging just those two. Buttons
  I won / I lost / Didn't finish, usable only by the two players (anyone else gets a private "not your match").
  Both agree -> final. One answers and the other is silent for 24 h -> that answer counts. They disagree -> posted
  in the mod queue with "<A> won / <B> won / Void". Nobody answers in 7 days -> expired. Final posts collapse to one
  line, e.g. `🏆 @A beat @B · @A 1032 (+16) · @B 984 (−16) · #123`.
- Elo: one rating per Discord account, start 1000, K 40 for a player's first 10 rated matches then 20, "didn't
  finish" = no change, only the first 3 decided matches of a pair per UTC day are rated, never the same account on
  both sides. Mods can `/void <match>` up to 7 days after its result; ratings are replayed in battle order.
- Leaderboard (`/leaderboard`, weekly post): Discord names as plain text (server nickname, else display name), players
  with 5+ rated matches and one in the last 30 days.
- `/profile [@user]`: rating, rank, record, active playtime, level, linked profiles.
- Levels: 1 XP per active minute (at most 120 XP per UTC day from playtime) + 20 XP per confirmed match; level n
  needs 50·n·(n−1) XP (2 at 100, 5 at 1000, 10 at 4500). The bot creates roles "FFC Level 5/10/15/20/30/40/50"
  under its own role and gives each linked member only the highest one reached (checked every 15 min).
- Mods (configured role, or Administrator): `/history @user`, `/void`, the mod-queue buttons, `/unlink-player`.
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
`go test ./...` (unit: report state machine, Elo, levels, permissions, rendering, config). Store test:
`FFCBOT_TEST_PG=postgres://user:pass@host:port/throwawaydb go test -run Store ./...` (wipes that database's tables).
