# ffcbot: the FFC Discord bot

Separate Go module (own `go.mod`, so the game server never links discordgo). It talks to the game server only
through the loopback bot API (`/api/ffc/bot/*`, FFC.md "Discord bot data") and keeps its state in its own Postgres
database. No privileged gateway intents; it cannot read chat.

## Now (batch 198); everything below is the history, oldest first
- **Players**: `/link`, `/settings` (unlink, Ranked or Casual, delete my data), `/profile`, `/code`, `/leaderboard`, `/tournament`,
  `/help` and the buttons on the bot's posts. There is no `/unlink` or `/forget-me` command any more.
- **Replay videos** (batch 178, `video.go`; only with `"replay_videos": true` in ffcbot.json, after a restart): `/video` lists the player's
  last battles and gives a link where the video of one appears. The game server has its own switch, the queue and the limits (FFC.md).
- **Levels**: 6 (`MaxRank`, `rank_xp`), roles "FFC Level 1" to "FFC Level 6" that servers may rename.
- Everybody starts as **Casual**. With `rating_modes` on, only matches of two **Ranked** players (and tournament sets) are posted.
- **Connection help** is under `/help`: there is no `/dns` or `/error` command (batch 29), whatever the history below says.
- **Mods** (the server's mod role, or Administrator): everything under `/mod`, also in the parts below that say "head mods" or
  "owner": transfers, unlinking, entering and correcting matches, restores, error texts, this server's channels. A mod never decides
  their own match, pair or tournament set, and can't unlink their own banned game.
- **Administrators**: `/admin mod-role` in their own server (its mods can then decide scores of every server). `/admin export`: only the owner and
  Administrators of the main server.
- **Add a server**: 1. add `{"guild_id": "<id>", "linked_role": "Fighter"}` to `guilds` in /etc/ffcbot/ffcbot.json; 2. `sudo systemctl kill -s HUP
  ffcbot`; 3. only then send the invite link (before step 2 the bot leaves again and names the id):
  `https://discord.com/oauth2/authorize?client_id=<app_id>&scope=bot+applications.commands&permissions=<bits>` with the permissions in `permNames`
  (setup_channels.go) and Manage Events; 4. their admin selects **Set up channels** on the bot's hello (`setup198.go`: once per server, in its system
  channel, only while nothing is set) or runs `/mod setup create-channels`; 5. set the mod role with `/admin mod-role`: it also gets into #mod.
- **Mod tools with buttons** (batch 198, `modtools198.go`): two accounts on one console, a missed match, the proof for a lost friend code, **Move it
  back**, **Undo** under a given friend code and under a mod's own answer. `/help` has the menu too. A mod role that was deleted counts as none.
- **Buttons only** since batch 198 (`removed198.go` answers a client that still shows the old command): pairs, board, bot stats, taking a pair off a
  list, giving back or closing a restore request, unlinking a player, moving an account. `/mod match enter` has who and when, `fix-score` the
  match. A player who left the server: **Look up a player** by name, friend code or Discord ID.
- **No result**: mods have one choice, **It doesn't count** (`ClaimDNF`, final, "mod:<id>"), at any age, Undo 24 hours. `StateVoid` is only in old rows.
- **Mod dashboard**: moves to the bottom of its channel when something new needs a mod (`dash_move.go`: once a minute at most, not when it is the last
  message). A lost channel or permission is one thing on it (`lost198.go`).
- **Turning posts off**: `/mod setup turn-off` (`turnoff198.go`; not match posts, notes for mods, mod log). "off" beats the config file.
- **Menus** (batch 198): players have one (`help_card.go`: on the panel, `/help` and every help page), mods have one (`features_guide.go`,
  "Mod tools": on the Mod dashboard post and under its answers; situations with their tool, and every `/mod` command). "What else can I do?",
  "How to mod" and the topic buttons of old posts open the same pages (`helpAlias`, `modMenuAlias`).
- **Gone** since batch 198: `/mod setup consolidate`, the rules post (`post_rules`), the tier "Nigo" (it is S+). `/crosscode` (`/code` has both codes), the options of `/settings`
  (all on its card; the rating role's button only while `rating_tiers.guilds` names a server), `/leaderboard page`, `/vivo page`. An old command list that
  still sends them gets the card, page 1 or the first page.
- **Monday posts** come only with something to show: a player on the board or a highlight; for the mods, an unusual match.
- **What is stored**: `DataPolicyText()` in `data_policy.go`.
- **The game server's results** (`serverresults.go`; a few minutes after a match, only for battles it recorded):
  - The post shows the score, with **That's right** (`serverclaim.go`). "I won" becomes the exact score when the server's is clear.
  - The tier is the highest tier of a vivosaur on either team, by the mods' tier list (`teamtier.go`). A vivosaur that isn't
    listed = no tier. Without results the players pick it.
  - `server_finals` (`serverfinal.go`), batch 198: `"on"` (default): the game server's result makes a match final by itself, seconds after the
    players left: knockouts, give-ups and a console that vanished. What players answered before doesn't matter. The post waits for the
    result for up to 3 minutes (`holdPost`), so it is the result; a session without a battle gets no post. Players are asked only when the
    server can't tell a battle or has no recording. `"off"`: the players answer and see the server's score, as before. `"auto"`: "on" after 10
    decided matches that agree with the server and none that differs. Changed with SIGHUP.
  - **Contest** (`contest.go`) on such a result: either player, 24 hours, one at a time: another score, or "it doesn't count". The other
    player's **Agree** applies it; **No** or 24 hours of silence sends it to the mods with both views, and how often the player contested in
    the last 30 days (from 3 on). The result stands until it is decided. **No** by the player who asked takes it back, and so does
    **Take it back** under their private answer; then they can contest that match once more. A contest waits in the other player's **My matches** (**Answer #12**).
  - `Match.Result()` is the result that counts now; `onTournamentSession` is called each time it changes.
  - Older matches of two linked players join their match lists as casual ones (`pastbattles.go`).
  - A tournament can have a tier limit (`tierlimit.go`): the mods are told when a team is above it.
- **Dates**: a mod can enter a match of the last 7 days. A set's deadline goes by **Ready** only while nothing was played; after that
  the mods decide.

## What it does (owner decisions, 2026-12-06)
- `/link <friend code>` (any channel since batch 17a; it reads the code back with Confirm / Edit first): the player gets, privately, a one-time friend code to add in game
  within 15 minutes; when the game server sees that friend added, the profile is linked. A public "✅ @user linked
  <name> (melonDS|DS)" follows (`announce_links`). One Discord account can link many profiles; a profile belongs to
  one account. `/unlink [friend_code]`. Mods: `/mod unlink-player @user [friend_code]`.
- Session reports (owner decision 2026-12-07): the game server only sees two friends connect and leave; every
  rematch in between is console to console. So each SESSION the server saw connect and end, between two linked
  players on different accounts and lasting at least 2 minutes (shorter ones are stored as skipped, never posted),
  is posted once in the battle channel of every configured server where both are members, pinging just those two
  (batch 21: every approved server where either is a member; each player is pinged only in their home server).
  Buttons: **Report score** opens a form (My wins / Their wins / Draws, each 0-20, empty = 0, at least 1 battle) and
  **Didn't finish**; usable only by the two players (anyone else gets a private "not your match"). A player may
  re-submit until the session is final (latest counts). Same score from both -> final. One reports and the other is
  silent for 24 h -> that report counts (batch 16 gave 48 h when the silent player wasn't in the main server; batch 21: 24 h for everyone). Different scores, or a score against Didn't finish -> (batch 16) a private Fix mine / Send to mods prompt; the mod queue with
  "Use <A>'s score / Use <B>'s score / Void". Nobody reports within the report window -> expired (batch 20: 24 h; was 7 days. Batch 21: no more 48 h for new matches). Final posts collapse to one line:
  `🏆 @A won 3–2 vs @B (1 draw) · @A 1032 (+16) · @B 984 (−16) · #123`, a drawn session
  `🤝 @A 2–2 @B · …`, and (batch 16) "(didn't count for rating: you two reached today's limit)" when a cap applied (batch 20 wording).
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
  playtime, season level and XP, last season's final level, in-game names (batch 17a: a card with the headline, the
  rest under **More stats**).
- XP and levels (per SEASON; called "rank" in the code): playtime XP = 36 XP per active hour (1 XP per 100 s), at most 144 XP (4 hours) per
  server day (days = the game server's playtime rows); match XP per RATED session: 50, the same for a win, draw
  or loss (batch 16, owner 2026-12-12: "give everyone the same amount"; was win 100, draw 30, loss 10. Sessions over a daily cap, voided, expired or didn't
  finish give none, so match XP has the same daily limits as rating, and a void takes it back). Levels by season XP
  (config `rank_xp`, one table so it can be retuned after real data; default `DefaultRankXP` in ranks.go): Level 1 = 0
  (every linked player), 2 = 300, 3 = 1,000, 4 = 3,000, 5 = 8,000, 6 = 21,500 (six levels since batch 196; ten before batch 195, with the same top). Basis
  (owner 2026-12-07) of the top level: "2 hours a day, every day, for the whole season" at the old match XP (≈ 237 XP a day x ~91 days
  ≈ 21,600 XP; with the match XP of batch 16 the same day is 222 XP, ≈ 20,200 a season, just short of it). They get
  retuned after Season 1. XP is recomputed from the stored sessions every time, so the new values apply to the whole
  current season at once (past seasons' saved final levels don't change). Roles
  "FFC Level 1" .. "FFC Level 6" are created under the bot's role, ordered so Level 6 is highest; each linked member
  holds exactly their current level's role (checked every 15 min). Servers can rename the roles: the bot
  knows them by their stored id and leaves the name (batch 195; only its own old "FFC Rank N" becomes "FFC Level N"). The bot's
  messages still say "Level N". The bot only ever deletes roles of the first level system, and since batch 195 those of the old levels (7-10) it made itself
  (still called "FFC Level N" and without staff permissions), by their stored id, never by name. (Batch 17a's themed level names and the `level_names` key were removed
  again, owner 2026-12-12.)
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

## Main server and offshoots (owner, 2026-12-09; REPLACED by batch 21, below: all approved servers are equal; adding a server: "Now")
- `guilds` in the config is the ALLOWLIST. Exactly one entry has `"main": true`: the main FFC server; the others are
  its offshoots. (Older configs: with no `main`, the first `trusted` guild is the main server, or the only guild
  when there is one; a warning is logged.) Channel ids and the mod role may be left out of the file: a server admin
  (Manage Server) sets them with `/setup` (links, battle, leaderboard, mod queue, tournament and mod log channels, mod
  role, weekly leaderboard scope; `post_rules` posts and pins the rules; batch 17c: `mod_dashboard`); they are stored in `guild_settings` and win over the file.
- Ratings, XP, levels and the battle record are combined across all servers (one per Discord account). Level roles
  are given in every approved server the player is in.
- (Before batch 21.) Battle reports: ALWAYS posted in the main server's battle channel, which is the only copy that pings the two
  players; every offshoot (with a battle channel) where at least one of them is a member gets an identical copy
  (mentions rendered, same working buttons, edited together) that pings nobody. Edits never ping.
- (Before batch 21.) Disputes went to the main server's mod queue only, and only main-server mods (mod role or Administrator) could settle
  them, `/match void`, `/mod unlink-player`, someone else's match list in `/profile` and the restore reviews (`/restore`).
  Offshoot mods are told results are handled in the main server.
- (Before batch 21.) `/link` in an offshoot added a line that reports appear there and in the main server; `main_invite_url`
  (optional, a discord.gg / discord.com/invite link) was shown with it. Batch 21: no such line; the key is still accepted.
- `/leaderboard` is global with that server's nicknames; `scope:This server` keeps only its members. Weekly post per
  server: `weekly_scope` "global" or "server" (config or `/setup`; batch 21: default global in every server; was
  server-only in offshoots).

## Tournaments (owner, 2026-12-09)
- One server per tournament, one active (sign-ups or running) tournament per server. Only members with a linked
  profile can join. Run by that server's mods (its mod role, Manage Server or Administrator), in the main server or any
  offshoot. Pairings and the bracket stay in that server's tournament channel; the set itself is decided by the normal
  battle report (labelled "Tournament match: <name> (<server>) …"), and disputes of tournament matches go to the main
  server's mod queue like any other. The tournament's own mods can still `/tournament-admin set-result` and `forfeit`.
- `/tournament-admin create name format best_of [signup_deadline] [round_hours] [swiss_rounds] [seeding]`
  (batch 17c: `[starts_at]`, the Discord event's start; both dates are pickers):
  format `double_elimination`, `swiss` or `round_robin` (batch 14, below); best of 1, 3 or 5; tournament sets never count for Elo (owner 2026-12-09:
  no `rated` option; they change no Elo and give no match XP, their battles still count in the battle record); sign-up deadline `YYYY-MM-DD HH:MM` Eastern; `round_hours` = time to play each set
  (0 = none); Swiss rounds default ceil(log2 players); seeding by Elo (default) or random.
- Players: `/tournament join`, `/tournament leave` (before the start), `/tournament bracket` (anyone, privately).
- Mods: `/tournament-admin start` (seeds, posts the bracket and the pairings), `/tournament-admin forfeit @player` (drops the
  player: every remaining set is lost), `/tournament-admin set-result set a_wins b_wins` (set = its number on the bracket;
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
  run yet (a late second answer is refused); answers after the expiry are refused.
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
- Battle posts: ~18 h after a one-sided report (6 h before it counts) and (batch 20) 6 h before an unreported session expires (18 h, or 42 h with the 48 h window; was 3 days),
  the post gets a reminder line naming the players as text, no ping (batch 16: `/settings reminders` was cut).
- Disputes open for 48 h get one reminder line in the mod queue.
- Tournaments: pairing posts show both friend codes and get a reminder line at half the play time and 1 h before
  the deadline. Optional check-in: `/tournament-admin create … check_in_minutes:N`; `/tournament-admin start` then opens
  check-in (one post pinging the signed-up players, a **Check in** button); it starts by itself when the time is up
  with the players who checked in (fewer than 2 = cancelled), or early with a second `/tournament-admin start`.
  `/tournament drop`: a player leaves (before the start) or forfeits the rest (after).
- Mod log (`log_channel`, config or `/setup`): every mod action (voids, mod-queue decisions, set-result, forfeits,
  /match, /mod transfer, /mod unlink-player, /mod export, setup changes), forget-me requests, season rollovers, new game-server
  bans. Batch 43: the bot's start, game-server API/poll failures and recoveries, config reloads, missing bot
  permissions and the owner's /admin actions (export, transfer, error-edit, setup) go to the journal only
  (`journalctl -u ffcbot`), never to Discord.

New commands
- `/help` (private), `/setup post_rules` (rules post, pinned when the bot may).
- `/leaderboard [page]` (20 a page; "You are #k"); names show "DiscordName (in-game name)" when they differ.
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
- SIGHUP reloads the config file (guilds, invite URL, announce_links, weekly post, tier_labels, vivosaur_names, rating_modes;
  any other changed setting needs a restart, and the log names it); new guilds' commands are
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
- `/dns`: our DNS (config `dns_ip`; unset = "ask a mod") and tips: Primary = Secondary, Open/WEP only on a DS or DS Lite
  (batch 193: a DSi and 3DS can use WPA), 3DS "Connection Settings", hotspot power saving off, melonDS and Delta notes. Public reply.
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
Commands (bulk-overwritten in every server on start, so removed commands disappear from Discord; a reload (SIGHUP) sends them only to newly listed servers):
- Players: `/link`, `/code`, `/unlink`, `/profile [user]`, `/leaderboard [scope] [page]`, `/h2h user [vs]`, `/reports`,
  `/settings hide_from_leaderboard`, `/forget-me`, `/help [topic]`, `/error`, `/dns`, `/tournament join|leave|drop|bracket`.
- Mods (hidden from regular members with DefaultMemberPermissions Manage Messages; /setup Manage Server; server
  admins can change who sees them under Server Settings > Integrations, and the bot's own checks stay the real gate,
  so a mod-role member without Manage Messages needs that override to see them): `/match create|set-score|void`,
  `/mod unlink-player|transfer|export|stats`, `/restore list|resolve|dismiss|undo|check`,
  `/tournament-admin create|start|forfeit|set-result|next-round|cancel` (batch 17c: `|export`), `/setup`.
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

## Batch 17a: player UX and onboarding (owner, 2026-12-12)
Bot-only: no game-server or bot API change, no bot database migration (new state lives in the `meta` table). No DMs:
every answer below is ephemeral, a channel post or an edit, and nothing new pings.
- **Get started panel**: `/setup panel:#channel` (main-server admins, Manage Server) posts ONE message (batch 19: not pinned, kept at the bottom) with
  **Link my game** (friend-code form, then the /link flow), **My friend code**, **Connection help** (the connection
  help topic and /dns) and **How it works** (the /help card). Every answer is private. Meta `panel_channel:<guild>`,
  `panel_msg:<guild>`; checked every 10 minutes and posted again when deleted.
- **/link anywhere**: no "please use /link in #links" refusal; the answer is private wherever it is used, and the
  public ✅ still goes to the links channel when one is set. **Friend-code read-back**: /link and the form first show
  the code the way the game shows it ("123456 789012", the same 6+6 grouping as `/code`; not 4-4-4) with **Confirm** /
  **Edit**; only Confirm asks the game server. A code that isn't 12 digits is refused without a call.
- **Who won?**: **Report score** (and **Fix mine**) opens a private card: **I won / They won / Even / Didn't
  finish**, then an optional **Add battle counts** (the usual form). Picks are ordinary score claims, so the batch 16
  state machine (✅ Agree, mismatch prompt, Send to mods, 24/48 h window) is unchanged: I won = 1–0, They won = 0–1,
  Even = one draw; the rating only uses who won more battles. A pick naming the same winner as the other player's
  answer takes that answer (with its counts), so the result counts at once. Without counts a pick adds that one
  battle to the battle record. A same-winner count mismatch gets a clearer private note. Tournament sets skip the card
  (their battle wins decide the set) and open the form as before. `/reports` has a **Report #n** button per waiting
  match (the card as a new private message, so the list stays).
- **Missing battles explained**: `/reports`, the /link steps and `/profile` say "Only battles of 2+ minutes against
  linked players show up." `/profile` adds "N short matches (under 2 minutes) not posted in the last 30 days": the
  game server sends every battle, the bot stores those between two linked players (short ones as skipped), so short
  matches against linked players are counted; matches against unlinked players are never stored and can't be.
- **/profile card** (an embed; Components V2 exists in discordgo v0.29.0, but a deferred answer is filled in with
  WebhookEdit, which has no flags field to switch a message to V2): title = name, thumbnail = server (else own)
  avatar, parts split by a separator line: **Level N** with a text bar (`▰▰▰▰▰▰▱▱▱▱ 62% · 85 XP to Level 4`),
  **Rating** with its place, "🆕 Provisional (n/10 matches)" under 10 rated matches, "12 matches won · 31 battles
  won", and on your own profile "🎯 Rated matches left today: N (none left vs …)". **More stats** (private): full
  records, playtime and season XP (both private for hidden players; the public card shows them only the level), past seasons, streak, best rating, rival,
  in-game names.
- **Daily-limit warning**: an open battle post starts with "⚠️ Won't count for rating: …" when the pair's (3) or a
  player's (20) cap for that server day is already full (counted from that day's rated final matches; the replay
  stays the authority).
- **Level names**: removed again (owner, "Remove the level names"): level roles keep their plain "FFC Level N" names,
  and there is no `level_names` key (a config that still has it is refused at start, like any unknown key).
- **Leaderboard buttons**: `/leaderboard` gets ◀ ▶, **Jump to me** and a sort select (Rating, Level = this season
  from the last level sync, Most active = final matches in the last 30 days); the same players, 20 a page,
  provisional ones marked 🆕. The member who asked turns their message; anyone else gets a private copy.
- **Live leaderboard**: `/setup leaderboard_live:#channel` (Manage Server, any approved server) keeps one message
  that edits itself when the board changes, at most once per 5 minutes (minute loop), with the same buttons and
  select (presses answer privately); scope = the server's weekly scope; posted again when deleted. Meta
  `lblive_channel:<guild>`, `lblive_msg:<guild>`. The weekly post stays.
- **/help**: one card with three numbered steps (link, connect, battle) and a topic select; topics turn the same
  private card; the mods topic is offered to mods only. `/help topic:` still works.
- **Linked role**: config `linked_role` in a guild entry (a role name, ≤ 100 characters, no `@`/`<`). Created when
  missing (not mentionable, no permissions), id in meta `linked_role_id:<guild>`, renamed in place when the name
  changes. Given after a successful link and by a 15-minute sync (hourly full); taken on `/unlink` of the last
  profile, `/mod unlink-player` of all of them, `/forget-me` and a `/mod transfer` away. Without privileged intents
  the bot can't list members, so it never removes the role by scanning. Keep the bot's role above it.
- Config keys (all optional): `linked_role` (per guild). `/setup` options: `panel`,
  `leaderboard_live`. New loop: `uxTick` every minute (main.go). Custom ids of every new button, select and form start
  with `ux:` (ux.go).

## Batch 17b: social features, matchmaking and engagement (owner-approved, 2026-12-12)
New code in its own files (`hooks17b.go` and the files it names); shared files only carry one-line calls into it.
No DMs; nothing reads chat.
- **Looking for battle** (`lfb.go`): `/setup lfb_channel:#x` (Manage Server, any approved server) posts one message there
  (batch 19: not pinned, kept at the bottom) with **I want to battle**, **Stop looking** and (where the server pings) **🔔 Battle pings**.
  It lists everyone looking right now (one list for all servers, names as text in that server's form): name, the friend
  code of the linked profile they chose (a menu when they linked several), "waiting since" as a Discord relative time,
  and "N online" from the status poll. An entry lasts 30 minutes, or ends at **Stop looking** or when a battle of that
  player is recorded (not a connect-and-drop under 2 minutes). A player needs a linked profile; banned players can't
  be listed. The message is edited in place, at most once per 3 s and only when its text changes; a deleted board is
  posted again. Pings: an opt-in role (`lfb.ping_role`, default "Battle pings"; an existing role with that name is
  used, else it is created, not mentionable by members); members toggle it with the 🔔 button. When someone STARTS
  looking (not a refresh of their entry), the board's channel gets one short message pinging only that role, at most
  once per 15 minutes per server, only in servers that ping (`lfb.pings`, per server id; default on in the main server,
  off in offshoots) and only while the role exists. For that ping the bot needs **Mention All Roles** in that channel
  (a channel permission is enough), because the role is not mentionable. Edits never ping.
  Meta keys: `lfb_channel:<guild>`, `lfb_msg:<guild>`, `lfb_role:<guild>`, `lfb_ping_last:<guild>`.
- **Status additions** (`status17b.go`): the status embed shows "Looking to battle: N" (the board's entries).
  `/setup status_channel_name:#x` (Manage Server, any approved server; a voice or text channel) renames that channel to
  "🟢 N online" (a text channel shows it as "🟢-n-online"). Discord allows 2 renames per channel per 10 minutes, so the
  bot renames at most once every 10 minutes and only when the number changed (nothing while the game server doesn't
  answer). Needs Manage Channels on that channel. Meta keys: `status_name_channel:<guild>`, `status_name_last:<guild>`,
  `status_name_at:<guild>`.
- **Rematch?** (`rematch.go`): a finished battle post (final, any result, for 24 h after the match ended) gets a
  **🔁 Rematch?** button. Only the two players can press it (others get a private "only the two players"). It posts
  "🔁 @A wants a rematch with @B!" in that post's channel: in the main server it pings only the other player (never
  the one who pressed); in an offshoot copy it pings nobody. One per post (table `rematches`): that post's button
  then goes; the other server's copy keeps its own.
- **Achievements** (`achievements.go`): badges computed from history (final matches, finished tournaments, finished
  link requests plus the game server's current links) and stored in the `achievements` table with ON CONFLICT DO
  NOTHING, so the run is idempotent and repeatable: hourly from the minute tick (meta `ach_last`) and right before the
  weekly post. Once earned a badge stays (a later void doesn't take it back). "Match" = a final match with a score
  (not "didn't finish"; tournament and over-the-cap matches count). Badges: 🔗 Linked a friend code; 🎉 First match;
  🔟 10, 🎖️ 50, 💯 100 matches; 🤝 10 different opponents; 🔥 5 wins in a row (a loss or drawn match resets it);
  ⚔️ Beat the #1 player (owner 2026-12-12, was "Beat a top-10 player": the opponent held the #1 rating among
  players with 5+ rated matches just before that match; ties by id); 📅 Played every week of a season (ended seasons, 7-day weeks from the season start, the last may be
  shorter; Season 1 from the first match); 🥈 Tournament finalist (double elimination: the grand final's two players;
  Swiss/round robin: the top two who didn't drop); 🏆 Tournament champion. `/profile` shows them as emoji + name
  (standard Unicode emoji; application emojis would need uploaded images). Announced only in the weekly post (below),
  never pinged. The first run stores old history with `announce = false` (meta `achievements_seeded`), so the first
  weekly post isn't flooded. Deleted accounts earn none; `/forget-me` deletes a member's badges, `/mod transfer` moves
  them.
- **Weekly highlights** (`highlights.go`): the weekly leaderboard post gets an embed "This week's highlights" over the
  last 7 days: most active player (most final matches with a score), biggest upset (a rated match won by the player
  whose rating before it was lower; the largest gap), longest win streak (2+, within the week), new players (first
  finished link this week) and new badges (stored this week, `announce = true`). Players are mentions inside the
  embed, with the post's allowed_mentions empty: nobody is pinged. Hidden, banned and deleted players are left out; a
  server with `weekly_scope` "server" gets its members only. Nothing to show = no embed.
- **Season recap** (`recap.go`; since batch 198 only the best moments, in the top 10's post): at a season rollover, after the top 10, ONE recap message per server with a leaderboard
  channel: every active player (a final match with a score in that season) with the level reached (`season_results`),
  their matches and their best moment (the first that applies: won a tournament; tournament finalist; biggest upset
  won, "beat a player rated N higher"; longest win streak of 3+; battles won; "played this season"). Plain-text names,
  allowed_mentions empty: no pings. Hidden, banned and deleted players are left out; servers with `weekly_scope`
  "server" list their members only. The players go in embeds within Discord's limits (the rest as "…and N more
  players"). A failed post is retried every 10 min for 24 h (meta `season_recap_pending`, `season_recap:<guild>`).
- **Rating-tier roles** (`tiers.go`, optional twice over): a server gives them only when `rating_tiers.guilds` lists it
  (off everywhere by default), and a player only after `/settings rating_tier:on` (off by default; `off` removes the
  role). The tier is the highest band of `rating_tiers.tiers` (default FFC Bronze 0, FFC Silver 1000, FFC Gold 1100,
  FFC Platinum 1200; names and mins in the config, ascending) that the shown rating reaches, once the player has 5
  matches that counted for rating (like the leaderboard). Banned and deleted players get none. The roles are created
  when missing, never mentionable (an existing mentionable one is switched off), not hoisted, found again by stored id
  (table `tier_roles`), never deleted. Checked every 15 min and right after `/settings`, role changes paced like the
  level roles. `/forget-me` and `/mod transfer` mark the old account's row gone (table `rating_tier_optin`), so the
  next check removes its role and drops the row; a transfer carries the choice to the new account. Keep the bot's role
  above the tier roles.
- **Context menus** (`contextmenu.go`; registered with the other commands): right-click (long-press) a member, Apps,
  **View FFC profile**: that member's `/profile` (the same render), answered privately. Right-click a message, Apps,
  **Explain FFC error**: the 5-6 digit numbers in that message that are in the `/error` table (up to 3), each with its
  `/error` explanation, privately; "No error code found in that message." otherwise. No intent needed: Discord sends the
  clicked message in the interaction (`data.resolved.messages[target_id]`) and its content is one of the documented
  exceptions to the message-content intent ("Content of the message a message context menu command is used on",
  developer docs, Gateway > Message Content Intent). Nothing is stored.
- **Error codes editable by mods** (`errorcodes_db.go`): the `/error` table lives in table `error_codes`, seeded from the
  Go table (`ErrorTable`) with INSERT … ON CONFLICT DO NOTHING when the bot starts: a mod's edit is never overwritten,
  rows added to the Go table later are added. `/error` and "Explain FFC error" read the database copy (cached 5 min,
  dropped at each edit) and fall back to the Go table while the database doesn't answer or has no rows.
  `/mod error-edit code:<n>` (main-server mods) opens a form with the title (≤100) and steps (≤1500) of the row `/error`
  shows for that code (a range row changes for the whole range; a code no row covers gets a new single-code row);
  `{restore_url}` stays the restore page placeholder. The editor and time are saved and the main mod log gets
  "📝 @mod edited the /error text of 86420: **title**". `/mod error-list`: every row and who edited it, privately. The
  DNS flag and the source note stay as in the Go table.
- Config (optional, top level; read at start, a change needs a restart): `"lfb": {"ping_role": "Battle pings",
  "pings": {"<guild id>": true|false}}`, `"rating_tiers": {"guilds": {"<guild id>": true}, "tiers": [{"name": "FFC Bronze",
  "min": 0}, …]}` (at most 10 tiers, unique names, mins ascending).
- Database (idempotent, on start): tables `lfb_entries`, `rematches`, `achievements`, `rating_tier_optin`, `tier_roles`, `error_codes`.

## Batch 17c (owner, 2026-12-12): mod and tournament tooling
Pickers (autocomplete) instead of typed ids. Typing by hand still works everywhere; mod pickers suggest nothing to
non-mods; autocomplete can't wait, so names come from the bot's caches (else the in-game name, else "player …1234").
- `/match set-score|void match:`: matches of the last 14 days as "#123 · Alice vs Bob · Fri Dec 11, 8:15 PM ET · final
  3–2" (void: only the ones that can still be voided). `/restore … ref:`: the pending R-codes with the typed name and
  the candidate count (never the friend code); `/restore resolve|check profile:`: that R-code's candidates. The game
  server is asked at most every 30 s.
- `/tournament-admin set-result set:`: the running tournament's sets with both players (open ones first, then
  decided ones for corrections); `/tournament-admin forfeit player:` is now a picker of the players still in (a
  mention or a Discord id typed by hand works too); `/tournament bracket tournament:` shows an older tournament of
  this server by name (default the newest). `/unlink friend_code:`: your own linked profiles.
- Tournament dates (`signup_deadline`): presets "In 1 hour", "In 2 hours", "Tonight 8 PM ET" (until 7:30 PM),
  "Tomorrow 8 PM ET", the coming Friday 8 PM, Saturday 2 PM / 8 PM, Sunday 2 PM ET. Free text: `2026-12-20 18:00`
  (as before), `in 90 min`, `tonight 9:30pm`, `tomorrow 7pm`, `saturday 2pm`, `9pm` (a bare hour is PM), all Eastern.
  The reply shows the time as a Discord timestamp (in the reader's own time zone) to confirm.

Correction preview: `/match set-score` and `/match void` first replay the ratings with the change on a copy and
answer privately with the effect ("This changes 6 players' ratings: @A 1032→1018, @B 990→1004 …", biggest change
first, 12 named, the rest counted; a tournament match says its set is recomputed too), with **Confirm** and
**Cancel**. Only the mod who asked can press them (another mod is told "That button isn't yours"); nothing is saved
before Confirm, which runs the same checks again (own match, void window) and then does exactly what the command did
before. A preview can be confirmed for 15 minutes.

Set threads and the tournament role:
- When a set opens, its pairing post (friend codes, deadline, **Ready**) goes into a new private thread of the
  tournament channel, "Match 3 · <tournament>" (no player names: `/forget-me` can't rename threads), with only the
  two players added and pinged (tournaments may ping in the server running them). "Play on" notes of the set go
  there too. When the set is decided the post shows the result, a closing line (no pings) is posted and the thread
  is archived; a correction or `/forget-me` that edits the post unarchives it for the edit; a reopened set gets its
  thread back; when the tournament ends or is cancelled every set thread is archived. Mods with Manage Threads see
  private threads. Fallbacks: no private threads -> a public thread; no threads at all, or no posting in them -> the
  pairing post in the channel as before. Each reason goes to that server's mod log once per tournament, and the
  bot tries threads again after 30 minutes (no restart needed once the permission is given).
- Players hold a temporary role (`tournament_role`, default "In tournament"; not mentionable, not hoisted, created
  under the bot's role) from the start until they drop, are forfeited, have no set left in a double elimination, or
  the tournament ends or is cancelled. The bot only takes it from members it gave it to (`tournament_role_holders`);
  `/forget-me` takes it too. No Manage Roles: skipped, one mod-log line per tournament.
- Config (optional): `"tournament_role": "In tournament"` (`"off"` = no role), `"tournament_threads": true`.
- Database (idempotent, on start): new tables `tournament_threads` (thread id, tournament, set, private, archived)
  and `tournament_role_holders` (server, member, tournament); the role id is in meta `tournament_role:<guild>`.
- Discord permissions in the tournament channel: Create Private Threads (else Create Public Threads), Send Messages
  in Threads, Manage Threads (archiving); server-wide Manage Roles for the tournament role.

Progress line and export:
- The bracket post (the tournament's announcement in its channel) and `/tournament bracket` show the stage under
  the title: "📍 Sign-ups → Check-in → **Round 2 of 4** → Finals" (Check-in only when the tournament has one;
  double elimination: the winners-bracket rounds, "Losers bracket" while only losers sets are left, then Finals;
  Swiss and round robin: the rounds, then Final standings; then Finished or Cancelled).
- `/tournament-admin export [tournament]` (this server's mods; default the newest tournament here): the bracket and
  results as two files, privately: `<name>-<id>.json` (tournament, players with seed, rating at the start, dropped
  and checked-in, every set with both players, score, winner, forfeit and who decided it, and the standings for
  Swiss / round robin) and `<name>-<id>.csv` (one row per set). Players appear as Discord id plus the name shown in
  that server; byes and unneeded bracket resets are left out; names can't start a spreadsheet formula.

Discord event per tournament:
- `/tournament-admin create … [starts_at]` (new option, same pickers and free text as the deadline) also makes a
  server event: external, location "FFC online / Discord", guild-only, start = `starts_at`, else the sign-up
  deadline, planned end 3 hours later. Members select **Interested** and Discord sends its own reminders (the bot
  still never DMs). Its description shows the format and the stage line; it is edited only when that changes, goes
  live when the tournament starts, ends when it finishes; a cancel cancels it (or ends it, once live). No start
  time, or one less than a minute away: no event, and the create reply says so. An event deleted by hand is left
  alone.
- Needs **Manage Events** (shown as Create Events / Manage Events). Without it: no event, the reply says so and
  the mod log gets one line per tournament.
- Config (optional): `"tournament_events": true`. Database (idempotent): new table `tournament_events`
  (tournament, starts_at, event id, what it shows, status).

Sign-up buttons: the bracket post (the tournament's announcement) has **Sign up** and **Withdraw** while sign-ups
are open (only Withdraw during check-in); they do exactly what `/tournament join` and `/tournament leave` do (same
checks, private answers) and go when the tournament starts. An old post's buttons never act on a newer tournament.

Mod dashboard: `/setup mod_dashboard:#channel` (main server, Manage Server; keep the channel mods-only) keeps ONE
message there that edits itself:
- ⚖️ open disputes (oldest first, "⏰ over 48 h", "modded result"); ⏳ tournament sets waiting on the mods (deadline
  passed, or tied at/past the needed wins); 🏟️ double no-shows (both of those: the main server's running
  tournament; offshoot tournaments are run by their own mods); ♻️ pending restore R-codes (count of candidates
  only: no typed name, no friend code); 🔎 the integrity flags of the last 7 days (counts; when the summary is on).
  Ten lines per section, then "… and N more"; no pings.
- One button per item (25 at most): **Settle #123** shows the mod-queue choices privately (the usual buttons);
  **Set 3 · <tournament>** offers "<player> takes the set" (recorded as a 2–0 / 3–0 / 1–0 set-result; only the
  pressing mod's buttons work); **R-12** shows that review with its candidates and "Resolve onto <id>" for those
  that can be picked, which opens the usual confirm prompt; **Integrity details** shows the week's summary.
  Main-server mods only (set buttons: that server's tournament mods); a mod's own matches stay refused.
- Debounced: every mod action (anything posted to the mod log) and every new dispute ask for a refresh 10 s later
  (one for all requests in between); a refresh every 5 minutes picks up new R-codes and deadlines. The message is
  edited only when what it shows changed; a deleted one is posted again. Meta `dashboard_channel:<guild>`,
  `dashboard_msg:<guild>`; no schema change.

Privacy and data: `/help topic:Your data` ends with a short "what the bot keeps and for how long"
(`DataPolicyText()` in data_policy.go; batch 17a's new /help can call it). The rules post (`/setup post_rules`) only
points to it, so it stays within one embed. Every period is one the code has: the bot deletes nothing on a timer;
the game server's `purge` (personalDataRetentionDays, default 365); 15-minute link codes. Change the text when one of those changes.

### Ranked or Casual (batch 125, `modes.go`)
Off until `"rating_modes": true` in `ffcbot.json` (SIGHUP is enough; setting it back turns it off). Each player picks Ranked or
Casual on the `/settings` card; Casual until they do. A match counts only if both were Ranked when it started
(`member_modes` keeps every choice with its time). Any other match is casual: stored as skipped (`skip_reason` "casual"),
not posted, no score asked, no rating or match XP. It is in the players' match list with what the game server saw, and the
profile counts its battles with a sure winner. Sets of a running tournament always count. The **Ranked** role only shows the choice.
Batch 126: the role is given and taken in every server of the bot the player is in, and taken by `/settings forget_me`.
Within 10 minutes after the switch is turned on, every Ranked player has the role and the Get started panels say how to choose;
after it is turned off, the bot deletes its Ranked roles (don't hang permissions on them) and the choices stay saved. The help
texts, the answer after linking and the panel follow the switch (`modeTexts`). The bot isn't told when somebody joins a server, so a
Ranked player who joins another one later gets the role there when they open `/settings` in it. A pinned rules post keeps its text until
`/mod setup` posts it again.

### Server results (batch 124, `serverresults.go`)
The game server replays each recorded battle; the results are there seconds after the players left (batch 198). Every 5 seconds the bot
copies those of its own matches (both players linked) into `server_games` and their sum into `matches.server_saw`. The server says how
many battles the match has (`total`), so the sum is complete when they are all there; without that number (an older server) it is taken
5 minutes after the newest one. `matches.server_shown` is the sum the bot has handled. What it does with it: `server_finals`, at the top.
`/stats` counts final scores that are what the server saw, and ones that differ (also in the journal).

With `server_finals` `"off"` (and `"auto"` until it starts): the post of an open match shows "The game server saw: A 3–2 B" with **That's
right** (`serverclaim.go`, batch 172); the private who-won card has the same button. A press saves that score as the player's own answer, so
the usual rules decide: both agree = final, one answer and 24 h = final, different answers = a mod. With a battle it couldn't tell there is
nothing to confirm.

### What the bot keeps
The text players see is `DataPolicyText()` in `data_policy.go` (`/help`, "What the bot keeps"). It is the only copy: change it there.

## Batch 17: integration of 17a, 17b and 17c (2026-12-12)
The three parts were built side by side and applied in the order 17a, 17b, 17c. Where they meet:
- **Commands** (final; bulk-overwritten on start):
  - Players: `/link`, `/code`, `/unlink`, `/profile [user]`, `/leaderboard [scope] [page]`, `/h2h user [vs]`,
    `/reports`, `/settings hide_from_leaderboard|rating_tier`, `/forget-me`, `/help [topic]`, `/error`, `/dns`,
    `/tournament join|leave|drop|bracket`.
  - Mods (Manage Messages by default; the bot's own checks stay the gate): `/match create|set-score|void`,
    `/mod unlink-player|transfer|export|stats|error-edit|error-list`, `/restore list|resolve|dismiss|undo|check`,
    `/tournament-admin create|start|forfeit|set-result|next-round|cancel|export`.
  - Admins (Manage Server): `/setup`.
  - Context menus (Apps): **View FFC profile** (user), **Explain FFC error** (message).
- **`/setup` options** (15 of Discord's 25, flat, no restructuring needed; batch 18 adds `create_channels` after
  `mod_dashboard`, 16 now): `links_channel`, `battle_channel`,
  `leaderboard_channel`, `modqueue_channel`, `tournament_channel`, `mod_role`, `weekly_scope`, `log_channel`,
  `post_rules`, `status_channel` (main server), `panel` (17a, main server), `leaderboard_live` (17a), `mod_dashboard`
  (17c, main server), `lfb_channel` (17b), `status_channel_name` (17b). The reply lists each one's state.
  `TestCommandList` pins the list and checks the 25-option limit for every command and subcommand.
- **/profile**: 17a's card; 17b's badges are the last line of the headline (public), under the short-match note.
  "View FFC profile" shows the same card privately.
- **Rematch?** (17b) is added wherever a battle post is (re-)rendered, including after 17a's who-won picks (they go
  through the same render).
- **/help**: 17a's card and topic select; 17b's lines (rematch and looking-for-battle in Battles, badges in Rating,
  the tier choice in Your data, "Explain FFC error" in Connection help) and 17c's (Sign up / Withdraw and private
  set threads in Tournaments, pickers, previews, export and the dashboard in For mods, which stays mods-only) are in
  the topics; Your data ends with `DataPolicyText()` (now also naming badges, the tier choice and looking-for-battle
  entries). The rules post (`post_rules`, one embed) uses the topics with two pointers instead of long parts: Your
  data points to `/help topic:Your data`, Connection help to `/help topic:Connection help` for the friend-code restore.
- **Glue** (integration17.go): `/unlink` and `/mod unlink-player` take the player off the looking-for-battle board
  when the profile it shows goes (the board only lists linked players); `/forget-me` and `/mod transfer` refresh the
  boards at once (the old account's entry is dropped with its other rows); a transfer gives the new account the
  "Linked ✅" role right away (the old one loses it as before; badges and the tier choice move in the store hook).
- Tests: the database tests' fake-Discord helpers of 17b and 17c were renamed (`routeDiscord17b`, `routeDiscord17c`,
  `b17cBot`) because 17a had the same names. `TestForgetMeRerendersPostsPostgres` uses a snowflake-sized id for the
  forgotten player (a tournament id 111 made `trn:111:0` and failed it now and then).

## Batch 18: `/setup create_channels` (owner, 2026-12-12; REPLACED: three channels, `/mod setup create-channels`, see "Now")
Owner: "So I need to make each channel manually?" Now one command sets up a server (setup_channels.go).
- `/setup create_channels:True` (Manage Server, the /setup gate; on its own, not mixed with other options) answers
  privately with a **preview**: every setting this server uses that is NOT set yet, the channel it would get, what
  stays as it is, and **Create** / **Cancel** buttons that only the asking admin can press, for 15 minutes. Settings
  already set (in the config file or by `/setup`) are never touched. Pressing Create works the plan out again.
- Channels go in a category **FFC BOT** (an existing category of that name, any case, is reused; a new one gets no
  overwrites of its own). Only the channels a server uses are made:

  | Channel | Settings | Main | Offshoot | Overwrites |
  |---|---|---|---|---|
  | #links | `links_channel`, `panel` (main) | ✓ | ✓ | public read-only |
  | #battle-reports | `battle_channel` | ✓ | ✓ | public read-only |
  | #leaderboard | `leaderboard_channel`, `leaderboard_live` | ✓ | ✓ | public read-only |
  | #status | `status_channel` | ✓ | | public read-only |
  | #tournaments | `tournament_channel` | ✓ | ✓ | public read-only + the bot's thread permissions |
  | #looking-for-battle | `lfb_channel` | ✓ | ✓ | public read-only + the bot's Mention All Roles where the board pings (`lfb.pings`; main server by default) |
  | #mod-queue | `modqueue_channel` | ✓ | ✓ (tournament notes) | mods only |
  | #mod-log | `log_channel` | ✓ | ✓ (mod actions) | mods only |
  | #mod-dashboard | `mod_dashboard` | ✓ | | mods only |

  The panel and the live leaderboard share #links and #leaderboard; when `links_channel` / `leaderboard_channel` is
  already set, they use that channel instead (the preview says so). `status_channel_name` (the "🟢 N online" rename)
  is not created: pick a channel for it by hand.
- **Public read-only**: @everyone denied Send Messages, Create Public Threads and Create Private Threads (viewing is
  left to the server's own @everyone setting, so verification gates keep working; Send Messages in Threads stays, so
  players can write in their private set threads); the bot (member overwrite) allowed View Channel, Send Messages,
  Embed Links, Read Message History, plus Manage Messages (pins) when it has it, in #tournaments Create Private/Public
  Threads, Send Messages in Threads (and Manage Threads when it has it), in a pinging #looking-for-battle Mention
  @everyone, @here, and All Roles. **Mods only**: @everyone denied View Channel; the mod role allowed View Channel,
  Send Messages, Read Message History; the bot as above; admins see them through Administrator. No mod role set: no
  mod-role overwrite (admins only), and the preview warns.
- **Permissions**: Manage Channels, Manage Roles, and every bit the bot sets in an overwrite (View Channels, Send
  Messages, Embed Links, Read Message History, Create Public Threads, Create Private Threads, Send Messages in
  Threads; Mention All Roles where the board pings): Discord refuses an overwrite with a permission the bot lacks.
  The bot's server permissions (@everyone + its roles; Administrator = all) are checked at the preview and again at
  Create; anything missing is named and nothing is created. Without Manage Messages the preview notes the pins.
- **After Create**: each new channel is assigned through /setup's own code (SetGuildChannels for the channel
  settings, then the status embed, the panel, the live leaderboard, the mod dashboard and the looking-for-battle
  board setters, which post as usual), then the normal settings summary. A channel Discord refuses stops the run:
  what was created is assigned and listed, the rest is listed as not created with Discord's reason and stays unset
  (no setting points at a channel that doesn't exist; a new category left empty is removed); running the command
  again creates the rest. A double press creates nothing twice.
- No pings, no DMs; one mod-log line (after the settings, so a just-created #mod-log gets it).
- /help For mods names it. Tests: setup_channels_test.go (plans for main and offshoot, only unset settings, the
  overwrites, missing permissions, the preview), setup_channels_db_test.go (Postgres: preview, only the asker can
  confirm, Cancel and expiry, main and offshoot runs with their overwrites and settings, existing settings untouched,
  the missing-permission refusal at the preview and at Create, a partial failure and the second run).

## Batch 19: the panel and the board stay at the bottom (owner, 2026-12-12)
Owner: "Why not just keep those messages at the bottom always" / "Yes". The Get-started panel and every server's
looking-for-battle board are kept the LAST message of their channel (sticky.go). Every channel post of the bot goes
through `postMessage` (plus the public interaction answers of `replyPublic` and public `defer_`, and a public set
thread's "started a thread" line); a post in a channel that holds the panel or a board (the ✅ link announcements and
the /setup rules post in #links, the "X is looking for a battle!" ping in #looking-for-battle, or any other bot post
when an admin put the panel or board in a busier channel) marks that channel. After 60 s without another bot post
there (checked every 5 s), and at most once per channel per 60 s (meta `sticky_moved:<channel>`, kept over a
restart), the bot asks Discord for the channel's `last_message_id`; when the sticky message isn't last it posts a
fresh copy (the board with the current list, online count and buttons; `allowed_mentions` empty, so it never pings),
stores the new id (later board edits go there), THEN deletes the old copy: a failed delete leaves a duplicate, never
nothing, and the old id waits in `sticky_old:<channel>` for the next move. On start every sticky channel is checked
once the same way, which also fixes a member message below it (members can't post in these read-only channels unless
an admin changes the overwrites; the bot has no message events, so only its own posts and the start-up check move the
messages). Neither message is pinned any more (deleting its own message needs no Manage Messages; an old pin goes away
with the old copy). Bot-only: no server or bot API change, no database migration. Tests: sticky_test.go (link
announcement, burst, order, failed delete, start-up check, already last) and sticky_db_test.go (Postgres: the board
re-post keeps its entries, doesn't ping, later edits go to the new copy; start-up check with a failed delete).

## Batch 20: short, scannable player text (owner, 2026-12-12)
Owner (screenshot of the panel's "How it works"): "A lot of the text the bot outputs is way wordy and just a wall of
text"; approved rules ("Yes"): 5 lines or fewer per reply (more goes behind a button or into a /help topic); bullets or
numbered steps, one idea per line, plain words; each rule explained in ONE place only; lead with the action. Text only,
plus help-topic buttons; no logic, button id, custom_id prefix or database change; allowed_mentions unchanged.
- /help and the panel's How it works: the owner's four steps ("`/link` your game (once)", "Battle a linked friend
  online", "Select **Report score**: who won?", "The other player selects ✅ **Agree**"; batch 20 follow-up, owner: "Maybe do tap or press? Or maybe a different neutral word": every text says **Select** for buttons and menus), a row of topic buttons
  (`ux:ht:<topic>`, help_card.go; also usable under public posts: the answer is a new private card) and the topic select.
  Each topic is an embed (title + at most 8 short lines). New topics: Report deadlines, Levels and seasons, Finding a
  battle, DNS and Wi-Fi (= /dns), What the bot keeps (= the data policy). `/help topic:` has the same list.
- Where each rule lives (features.go comment; other texts point there with `HelpRef`, "`/help` → **Topic**"):
  2-minute minimum / linked players only / what a match is / `/reports`: Battles and reports; 24 h and 48 h
  windows (one-sided reports and the unreported expiry), Fix mine / Send to mods, the modded-ROM Dispute (24 h): Report deadlines; Elo, daily limits (3 per opponent,
  20 a day, day starts 6 AM Eastern), provisional, leaderboard entry: Rating; XP, levels, seasons, badges: Levels and
  seasons; the board, battle pings, rematch: Finding a battle; tournaments (never change ratings): Tournaments; error
  codes and the R-code restore: Connection help; no DMs, /settings, /forget-me: Your data; periods: What the bot keeps.
- The battle post's head line carries `#n`; the next line is the action. Cap labels say "reached today's limit" (the
  numbers are in /help Rating). /reports and the /link steps point to /help instead of repeating the 2-minute rule; the
  /profile card has it as its footer ("Missing a battle? /help → Battles and reports").
- Expiry (owner, after review: "Change to nobody reports in 24 hours instead of 7 days"): an unreported match expires
  after the report window from its end (`Report.ExpiresAt`): 24 h, 48 h when `long_window` is set. For a new session
  the bot sets `long_window` when it records it if either player isn't in the main server (InsertMatch writes it); the
  first answer then sets it for the silent player as before, AFTER the expiry check with the old window
  (`AnswerWith`), so an answer in time is never refused. A match with an answer never expires (the one-sided rule).
  The "No score yet" reminder now comes 6 h before the expiry (18 h / 42 h; was after 3 days); failed posts are
  retried for 48 h (`RetryPostsFor`; was 7 days). Mod-queue ageing (48 h) and the void window (7 days) are unchanged.
  On install, open unreported matches whose 24 h have passed (they were recorded without `long_window`) expire at the
  first minute tick.
- The rules post (`/setup post_rules`) is one embed per topic (linking, battles, deadlines, rating, tournaments) plus a
  "More help" embed (/help for the rest; the bot never DMs you).
- /error keeps the (mod-editable) table text; each of its lines is shown as a bullet.
- Left long on purpose: the data policy (9 lines: every period must stay listed), the mods topic, lists that are data
  (leaderboard rows, the last 5 matches on your own /profile, the bracket, the season recap), and mod-only replies.
- Tests: batch20_test.go (every player help topic, the index, the panel, /dns, the read-back and the /link steps fit 8
  lines and 600 characters, the policy 10 and 850; each rule's key phrase is in exactly one topic; topic buttons; the
  rules post's embeds stay under Discord's 6000 characters). Bot-only: no server or bot API change, no database
  migration.

## Batch 21: equal servers with home servers (owner, 2026-12-13)
Owner: "Is there any way to remove the main and side server divide?"; this design approved "Yes". Code: equal21.go,
store_batch21.go (and the call sites). Replaces "Main server and offshoots" above and every "main server only" note
in the earlier batches; the owner rule "battle reports ping only in the main server" is replaced by "each player is
pinged only in their home server". The other owner rules hold: no DMs, no IPs or locations, tournaments never change
Elo, self-hosted, no privileged intents.
- **All approved servers are equal.** `guilds` stays the allowlist. The Get-started panel (`/setup panel`), the mod
  dashboard (`/setup mod_dashboard`, one per server; it lists every open dispute and that server's tournament), the
  status embed (`/setup status_channel`, one per server; the "🟢 N online" rename already was), looking-for-battle
  pings (still the opt-in role; `lfb.pings` default ON in every server, was main only), restore reviews (`/restore`),
  disputes and the mod queue, `/match`, `/mod` and `/setup create_channels` (now the same full set everywhere,
  #status and #mod-dashboard included) work in every approved server. `weekly_scope` defaults to "global" in every
  server (an admin sets "server" with `/setup weekly_scope`).
- **Home server.** Each linked player has one (table `home_servers`): the server where they linked (set when the
  link finishes, never moved by a later link). `/settings home_server:` changes it (autocomplete: the approved
  servers they are a member of; another server, or one they aren't in, is refused). `/settings` shows it, and says
  so when they aren't in it. A deleted player has none; `/forget-me` deletes it, `/mod transfer` moves it.
- **Battle reports.** Posted in every approved server with a battle channel where either player is a member (as for
  copies before), all copies identical and kept in sync. A player is pinged ONLY in their home server, and only when
  they are a member there; every other copy has allowed_mentions without users, so nobody is pinged twice. A home
  server they left pings them nowhere (/reports, /profile, /link and /code still list waiting reports, linking the
  copy in the server they ask in, else the home server's). A match counts as posted once every copy that pings
  someone exists (else it is retried as before). Rematch? pings the other player only in that player's home server.
- **Report window: 24 h for everyone.** `long_window` is no longer set for new matches (not at record time, not at
  the first answer); matches recorded with it keep their 48 h. /help Report deadlines no longer mentions 48 h.
- **Mods of any approved server** (the server's mod role or Administrator) settle disputes (mod-queue buttons, the
  dashboard), run `/match create|set-score|void`, `/mod unlink-player|transfer|export|stats|error-edit|error-list`,
  `/restore list|resolve|dismiss|undo|check` and see someone else's matches in /profile. Tournaments stay
  single-server (that server's mods, its mod queue for set flags).
  - A dispute goes to the mod queue of each player's home server (once per server); when none of those has a mod
    queue, to every approved server's queue. The 48 h reminder goes to the same queues.
  - **First decision wins.** The decision is written with `UPDATE matches … WHERE id = $1 AND state = <the state the
    mod saw>` (Store.SaveReportIf; also for /match set-score and void), so of two simultaneous decisions exactly one
    lands. A later one gets "Already decided by @mod in <server>" privately and changes nothing. `matches.decided_in`
    keeps the deciding server.
  - The other servers' queue posts are edited to "✅ Settled by @mod in <server>: …" / "🚫 Voided by @mod in <server>",
    with the same buttons disabled.
  - Every decision (and every other mod action: unlink, transfer, export, /match, restores, error edits, ownership
    checks) goes to the mod log of EVERY approved server, naming the server, no pings. So does the weekly integrity
    summary. (Batch 43: the start line, health alerts and config reloads are journal-only now.)
  - R-codes: the first mod to resolve or dismiss an R-code (or to undo its restore) claims it in `restore_decisions`
    before the game server is asked; a later attempt from any server gets "Already decided by @mod in <server>"; a
    claim whose game-server call failed is released.
- **Head mods** (no longer exist: since batch 54 every mod may do all of this and `head_mod_role` is ignored; the same goes
  for "head mods" in every section below. Then: old-result corrections): `/match set-score` and `/match void` of a match that is already FINAL need
  a head mod; the preview and Confirm stay, and Confirm checks again. Settling a live dispute (buttons, or set-score
  of a disputed match) doesn't. Config `head_mod_role` per guild entry (a role id): members with it, or
  Administrator in that server, are head mods, also when they act from another approved server (the bot reads their
  roles there). No `head_mod_role` anywhere: the legacy main server's mod role (its Administrators too). Neither:
  Manage Server admins of the server where they run it. `/setup` shows the server's head-mod role.
- **Config.** `"main": true` is optional and legacy: it only supplies the defaults above (home server of players
  linked before batch 21 whose server is unknown; the head-mod role). At most one guild may have it; several guilds
  and none is fine now (was an error). `"trusted"` still picks it in old configs; a single guild is it. `main_invite_url`
  is accepted but no longer shown. New optional key `head_mod_role` (per guild, a Discord id). The live config loads
  unchanged.
- **Text.** /help Battles (pings only in your home server, `/settings home_server`), Report deadlines (24 h only),
  For mods (every server, first decision wins, head mods for final results), Connection help (post the R-code in any
  FFC server), the rules post (built from those topics), the data policy (home server listed with the settings) and
  the /setup summary ("Status: approved FFC server (all approved servers are equal)", "Head-mod role", warnings for
  every server). Buttons still say "Select"; the batch 20 length checks pass.
- **Database** (idempotent, on every start): table `home_servers (discord_id PK, guild_id, source 'link'|'default'|'user',
  updated_at)`, `matches.decided_in text DEFAULT ''`, table `restore_decisions (ref, kind PK, action, mod_id,
  guild_id, at)`. Backfill at start (Store.BackfillHomes, INSERT … ON CONFLICT DO NOTHING, so a second run adds
  nothing and never overwrites a row): every player with a finished link gets the server of their FIRST finished
  link; every other known player (ratings, both sides of every match; never a "(deleted player)") gets the legacy
  main server (skipped when no guild is flagged main; those players then fall back to the main flag at lookup, or
  have no home). No game-server or bot API change.
- Tests: batch21_test.go (head-mod roles and checks, the already-decided text, disabled queue buttons, the window),
  tournament_test.go (copies and pings per home server, a home server the player isn't in, dispute routing, mods of
  any server), batch21_db_test.go (Postgres: pings once per player at home only, no fallback ping, disputes routed to
  home queues, first decision wins through Discord and under two concurrent writes, R-code first-wins, the mod-log
  fan-out without pings, head-mod gating of set-score and void incl. a main mod acting from another server and a
  configured `head_mod_role`, backfill idempotency, /settings home_server, a finished link setting the home), and the
  batch 20 window test now checks 24 h for new matches and 48 h kept for a legacy `long_window` row. The older
  main/offshoot tests were moved to the new model.

## Batch 22: tier choice on the board and the vivosaur tier list (owner, 2026-12-13)
Owner: "When doing matchmaking let players choose what tier they are looking for opponents for, and maybe let them as
an "other" option let them type in. Can you also add a tier list command?"; clarified: tier = team/vivosaur tier, and
/tierlist is a vivosaur tier list. Code: tierlist.go, config_batch22.go, store_batch22.go, lfb.go. Owner rules hold:
no DMs, pings only through the opt-in Battle pings role, no IPs or locations, self-hosted, no privileged intents.
- **Tier on the looking-for-battle board.** **I want to battle** (after the game pick, for a player with more than
  one linked game) now answers privately with a select: **Any tier**, one "<label> tier" per `tier_labels` entry
  ("S tier", "A tier", …) and **Other…**. Other… opens a form with one short field (at most 40 characters; mentions,
  markdown and line breaks are stripped, empty is refused). Nothing is listed before the pick. The choice is stored
  on the entry (`lfb_entries.tier`, "" = any) and shown:
  - board: ``• **Nate** · `999100 000123` · wants: A tier · since <t:…:R>`` (any tier: no "wants" part; lines stop
    before the footer would be cut, the rest as "…and N more"), also in the sticky re-post (batch 19);
  - ping: `🎮 **Nate** wants to battle (A tier)! <@&role> · friend code on the board` (any tier: "wants to battle!");
    name and tier are escaped, allowed_mentions holds the role only, as before.
  A listed player who selects **I want to battle** again sees "You're on the board (wants: …)" and the same select
  changes the tier (time restarted, no new ping). **Stop looking** and the 30 minutes are unchanged. A tier whose
  label was taken out of the config is refused at the pick.
- **/tierlist** (public, 10 s per-user cooldown like /leaderboard; the text view below was removed in batch 23:
  /tierlist now shows only the mods' image): an embed "Vivosaur tier list", one line per tier
  (`**S** · Aeros, Spinax`), the configured labels in order, then any tier a row still has after its label was
  removed. Pages of at most 1000 characters (a tier too long for a page goes on as `**S** (more) · …`) with ◀ ▶: the
  member who ran it turns their message, anyone else gets a private copy (like /leaderboard). Empty list: one private
  line, "The tier list is empty. Mods: `/mod tier-set`." `/tierlist vivosaur:<name>` (autocomplete): that vivosaur's
  tier, note and "Updated <relative time>"; unknown names get a private line.
- **/mod tier-set vivosaur:<name> tier:<label> note:<optional, ≤100>** and **/mod tier-remove vivosaur:<name>**: mods
  of ANY approved server (CanModerate, as every /mod subcommand). The tier option autocompletes the configured labels
  (any other value is refused: Discord can't take choices from the config at run time). Names are trimmed, inner
  spaces collapsed, capped at 32 characters, without `@ < >` or backticks; unique ignoring case (a re-set keeps the
  new spelling). Notes get the same cleaning (≤100). Each change goes to every server's mod log, naming the server,
  no pings.
- **Autocomplete** of vivosaur names: the names on the list (shown with their tier); for tier-set also the optional
  `vivosaur_names` config list. **The repo has no vivosaur name list** (the API's optional `vivos.json` is generated
  from the ROM next to the game server, and is not in the repo), so any typed name can be set and the config key is
  there for the owner to fill.
- **Config** (optional, SIGHUP reloads both): `tier_labels` (default `["S","A","B","C","D"]`; at most 10 labels of
  1–16 characters, no `@`/`<`, no spaces around, no duplicates ignoring case), `vivosaur_names` (a list, at most
  1000 plain names of at most 32 characters). The live config loads unchanged.
- **Database** (idempotent, on every start): table `vivosaur_tiers (name, tier, note DEFAULT '', updated_by DEFAULT '',
  updated_at DEFAULT now())` with a unique index on `lower(name)`; `ALTER TABLE lfb_entries ADD COLUMN IF NOT EXISTS
  tier text NOT NULL DEFAULT ''`. `/mod transfer` and `/forget-me` rewrite `vivosaur_tiers.updated_by` like
  `error_codes.edited_by`. No game-server or bot API change.
- **Text.** /help Finding a battle: one line (pick a tier, Other…, select **I want to battle** again to change it).
  New topic **Vivosaur tier list** (/tierlist, the pages, one vivosaur). For mods: `/mod tier-set|tier-remove`. The
  rules post's "More help" names the tier list. Buttons say "Select"; the batch 20 length and one-home checks pass.
- Tests: batch22_test.go (label rules, name/note/Other… cleaning, grouping and paging of a 300-name list, the paging
  buttons, autocomplete matching, the exact board and ping lines, a full board of long tiers under the limit, the
  select and the form, help text), batch22_db_test.go (Postgres: store CRUD, case-insensitive uniqueness, transfer of
  the editor, idempotent schema; /tierlist empty, public, cooldown, one vivosaur; the mod gate in both servers;
  tier-set/remove with the mod-log fan-out without pings; sanitised names and notes; autocomplete with and without
  `vivosaur_names`; paging by the owner and by someone else; the board flow: select first, Other… form, empty refused,
  sanitised text on the board and in the ping with no user mention, a tier change without a ping, any tier, a removed
  label, Stop looking), the batch 17b/19 board tests (now through the select; the sticky re-post shows the tier),
  TestCommandList (/tierlist, /mod tier-set and tier-remove, both mod-gated) and the batch 20 guards.

## Batch 23: the official vivosaur roster, the seeded tiers and the mods' tier-list image (owner, 2026-12-13)
Owner: "The decomp has everything including the tier list image which should print when people use /tierlist"; "Make
sure you have the official long and short names of every vivo"; "Mods of the server will supply the image". Code:
roster.go (+ data/vivosaurs.tsv), tierimage.go, store_batch23.go, tierlist.go, config_batch22.go. Owner rules hold: no
DMs, no IPs or locations, self-hosted, no privileged intents (an attachment comes with the slash command's resolved
data).
- **Roster** (embedded with go:embed, `data/vivosaurs.tsv`, 204 lines: `id, short name, long name, tier, form, row`):
  the NA short and long names from the ROM (each unique ignoring case, across both columns), the in-game number (a
  super evolution shares its base form's number; row is the key), and the form ("base" or "super evolution of X").
  /tierlist, its autocomplete and `/mod tier-set|tier-remove` take the short OR the long name, ignoring case;
  `vivosaur_tiers` is keyed by the short name. Answers read `**T-Rex** (Tyrannosaurus) · #1 · **A** tier`, then the
  form for a super evolution ("Super evolution of T-Rex"), the note and "Updated <relative time>". Autocomplete
  labels: `T-Rex (Tyrannosaurus) · #1 · A tier` (value: the short name). A name not in the roster can still be set
  by a mod; the reply says it's "not in the game's list" (check the spelling), and the mod log adds "(not in the
  game's list)".
- **Seed, once** (at start, after the batch 21 backfill): rows typed earlier with a long name (or other capitals) get
  the short name (both spellings listed: the one updated last stays), idempotently; then, unless the meta key
  `vivosaur_tiers_seeded` exists, every roster entry's tier is inserted with `ON CONFLICT DO NOTHING` (a mod's entry
  is never overwritten), `updated_by = "seed (community list 2026-11-20)"`, the marker set in the same transaction
  (an advisory lock keeps two starts from racing). The log says `tier list: seeded N of 204 vivosaurs …`. A vivosaur
  the mods remove later is never added back.
- **Tiers**: the default `tier_labels` is `["Nigo","S+","S","A","B","C","D","D*","E","F"]` (best first, 10 = the
  maximum; D* = rated without the banned Infection skill: Krypto, E-Raptor). `+` and `*` were already valid; labels
  are shown escaped everywhere (`**D\***`, no italics). The looking-for-battle select now offers the ten labels (+ Any tier, Other…: 12 options).
- **Tier-list image**: `/mod tier-image image:<attachment>` (mods of ANY approved server): PNG, JPEG, WEBP or GIF of at
  most 8 MB. The declared size and type are checked first, then the bot downloads the file from Discord's CDN (https
  `cdn.discordapp.com` / `media.discordapp.net` only, 20 s, at most 8 MB read) and checks the bytes' real format. It
  is kept in the bot database (`tier_list_image`, one row: the latest, with uploader and time), so it survives the
  upload being deleted. `/mod tier-image remove:True` deletes it. Both go to every server's mod log, no pings
  ("🖼️ @mod set the tier-list image (PNG, 1.2 MB) (in **Server**)").
- **/tierlist** (no vivosaur; public, per-user cooldown as before):
  - with an image: deferred publicly, then one embed "Vivosaur tier list" with the image as a file attachment
    (`image: attachment://tierlist.png`), the caption "Community tier list · `/tierlist vivosaur:<name>` for one
    vivosaur" and the credit as the footer;
  - without one: one private line, "No tier list image yet. Mods: `/mod tier-image`." Owner (later the same day): "I
    don't want you to print the tierlist as text, just use the image": the batch 22 text pages, their ◀ ▶ buttons
    and the "Other" group are removed. A ◀ ▶ on an old text list answers privately with a pointer to `/tierlist`.
  `/tierlist vivosaur:<name>` stays (a lookup: one entry, credit in the footer); the tier data, the seed and
  `/mod tier-set|tier-remove` stay for it.
- **Credit** (on every /tierlist answer): "Tiers: community list by HydraHQ, Sydekic, Charlie, SurrealDestroyer,
  boots, EchoSpace, Ponyboy · kept by the mods". Source of the seed: the community doc "Tier List Vivosaur Placement
  Explanations" (as of 11/20/26). The Discord mods own the tier list from now on; the TSV is the starting copy.
- **Config**: `tier_labels` default changed (above); `vivosaur_names` is optional and redundant (still accepted,
  merged into `/mod tier-set` autocomplete). The live config (no tier_labels, no vivosaur_names) loads unchanged.
- **Database** (idempotent, on every start): table `tier_list_image (id int PRIMARY KEY CHECK (id = 1), content_type,
  data bytea, uploaded_by, uploaded_at)`; meta key `vivosaur_tiers_seeded`. `/mod transfer` and `/forget-me` rewrite
  `tier_list_image.uploaded_by`. No game-server or bot API change.
- **Text.** /help Vivosaur tier list: the mods' picture; one vivosaur by short or long name. For mods:
  `/mod tier-image image:<file>` (and `remove:True`); tier-set flags names not in the game's list. Buttons say
  "Select"; the batch 20 length and one-home checks pass.
- Tests: batch23_test.go (roster parse: 204 rows, unique names, forms, every seeded tier a default label, bad files
  refused; lookup and autocomplete by either name; labels with + and *, escaping; credit and caption lengths; attachment checks; help), batch23_db_test.go (Postgres: seed once, never over a
  mod's edit or a removal; long-name normalisation and merges, idempotent; /tierlist and tier-set/remove by long name,
  the "not in the game's list" flag; autocomplete; the image with a fake CDN: mod gate, size/type/host limits before
  download, the real bytes checked, storage, replace, the public post with the file, remove, the no-image line, the
  mod-log fan-out without pings, the uploader following a transfer), TestCommandList (`/mod tier-image`).

## Batch 25: /vivo, one vivosaur's stat card (owner, 2026-12-13)
Owner: "We don't need an individual vivo tierlist command, we need to have a stat command instead that can also include
the tier" (pointing at the community bot's stat block); "we should include even more info"; the plan: "Looks good".
Code: vivo.go, vivo_data.go, vivo_emoji.go (+ data/vivo/), tierlist.go, features.go. Owner rules hold: no DMs, no IPs
or locations, self-hosted, no privileged intents.
- **Data** (embedded with go:embed, `data/vivo/`): `vivosaur_stats.json` (from the game's ROM through the FFC decomp
  project, one object per creature row; the pack's FIELDS.md says which fields are confirmed and which inferred), the
  13 icons (`icons/`, the crit one from paleo.gg) and the 32x32 medals (`medal/`, `medal_gold/`, 210 each). At start every roster row (204) must
  have its JSON row with the same number and short name; rows 193-198 (story duplicates) are never shown. The tier
  is NOT the JSON's: it comes from `vivosaur_tiers` (the mods' list, `/mod tier-set`).
- **/vivo name:<vivosaur> [page:Stats|Skills|More]** (batch 192: the page everyone sees; Stats without it) (public, 10 s per-user cooldown like /leaderboard; autocomplete: the roster by short or
  long name, with the tier; the value is the short name). The card: title `#<number> <Short> (<Long>)`; the tier
  (or "Not on the tier list"), element, range and size (`Mid-Range / Large`); rank 20 with the default fossil (gold
  where the game allows it, else silver arms), each stat's total and, in brackets, `without the fossil + the fossil's bonus`; the crit chance right
  under the stats (and the one with type advantage when it differs); the support effect (Own or Enemy AZ, ↑/↓ %), one
  stat per line; the team groups; the tier note; the medal as
  the thumbnail (`attachment://medal.png`, 128 px nearest-neighbour, gold rim with a gold fossil); footer "Stats from
  the game data (FFC decomp project)".
- **Model picture**: the main card's big image is the vivosaur's 3D model (`attachment://model.png`), embedded in
  `data/model/<row>.png` (204 files, one per dex row, about 2 MB). Since batch 180 these are 220x180 pictures in the style of
  paleo.gg, where Gorgo, Cerato, Carno and Oloro come from. The Skills and More pages carry the medal only.
- **Buttons** (`vivo:<page>:<row>:<rank>:<fossil>`): Stats, Skills, More; on the stats page a Rank select (every rank,
  1 to 20: stats and support at that rank, e.g. Blitzigon rank 1 gold "LP **157** (57 + 100)") and a Fossil select (only when the vivosaur can
  hold more than one). A press on the public card answers with a private card for whoever pressed; a press on a
  private card turns it (like /help). Old or bad ids answer privately "This card is out of date".
- **Fossil bonus** (game code, confirmed by the decomp): the stats of the current rank are built first
  (`DinoMain_FillFieldsFromResource`), then the super fossil's bonus is added flat (`DinoMain_Update122` ->
  `DinoMain_AddFields`, `src/main/DinoMain_UpdateValue.c`); rank is never an input, so the same bonus applies at every
  rank (a super revival starts at rank 1 with it). It scales with the fossil's cleaning score: per stat
  `trunc(score x table / 100)` (gold at 100: +100 LP, +5 each; at 70: +70 LP, +3 each). Owner: "No fossil score
  picker, just assume 100": the card always uses score 100 and says so on the fossil line ("Gold fossil · score 100").
- **Skills page**: per skill: name, learn rank, FP, power and (in brackets) the power the game shows at rank 20 with
  the default fossil, target, status and chance, counter flags, description; the team skill; the link skill only when
  it isn't the first skill (it never is in this data).
- **More page**: ability, super evolution (into/from, with a Miraculous Fossil Rock; a silver fossil turns it back),
  immunities, growth in words (steady, early, late, in steps), dex text and museum line, era, diet, length, dig site
  or how to obtain it. Range multipliers are left out (which index is which position is inferred).
- **Inferred, marked "≈"** (only where it could mislead): the silver fossil part names (head/body/arms/legs) and the
  immunities other than Infection and Instant KO; a footnote explains ≈ on the More page.
- **Icons as application emojis**: at start (background) the bot lists its application's emojis and creates the
  missing ones of `ffc_rank ffc_lp ffc_atk ffc_def ffc_acc ffc_spd ffc_crit ffc_fire ffc_air ffc_earth ffc_water ffc_neutral
  ffc_legendary` (the game's icons, nearest-neighbour upscaled); ids in meta `vivo_emojis` ("name=id,..."); log `vivo
  emojis: 13 ready (N created)`. Any failure (no permission, Discord down) logs once and the card uses plain labels
  (❤️ LP, ⚔️ Atk, 🛡️ Def, 🎯 Acc, 👟 Spd, ⭐ rank, the element in words); emojis are used only when all 13 exist.
- **/tierlist** is the mods' image only: the `vivosaur:` option is gone (`/vivo` shows one vivosaur with its tier);
  the image caption reads "Community tier list · `/vivo` for one vivosaur".
- **Text.** /help topic "Vivosaurs and tier list": "`/vivo`: stats, skills and tier for any vivosaur", the card's
  buttons ("select **Skills** or **More**"), `/tierlist` pointing to `/vivo`. One home for /vivo; batch 20 guards pass.
- **Credit**: Stats from the game data (FFC decomp project).
- **Database**: no new table; meta key `vivo_emojis`. No game-server or bot API change.
- Tests: batch25_test.go (Blitzigon rank 20 gold: LP 540 (+100), Atk 86, Def 41, Acc 38, Spd 12, Own AZ +20/-10/+80/-40,
  crit 20 %; every dex row x 3 pages x 5 ranks x each fossil x emojis on/off within Discord's limits; autocomplete
  by either name, story duplicates never offered; the command, cooldown, unknown name; the buttons and selects, bad
  ids; medal size and nearest-neighbour; emojis created only when missing, fallback on any failure), batch25_db_test.go
  (the tier from the list on the card and after a select; emoji ids in meta), TestCommandList (/vivo).

## Batch 27: /dns from the owner's join instructions, the owner as the restore contact, /h2h options, retention text (owner, 2026-12-13)
Owner: "The /dns command is slightly wrong. Here are the join instructions for you to reference" (the text is the
source; its wording is used); "Instead of a mod it has to be specifically me"; "My username is @totomam not @toto";
/h2h: "It gives player suggestions for the first player, but the 2nd it's not clear how to add the 2nd"; retention:
"I agree with your suggestions". Code: dns.go, config_batch27.go, errorcodes.go, errorcodes_update27.go,
errorcodes_db.go, features.go, help_card.go, data_policy.go, bot.go. No emoji anywhere (owner rule); never a ping.
- **/dns** (public, cooldown as before): "Needs: Multiplayer unlocked in story. DS and DS Lite need open or WEP Wi-Fi.
  DSi and 3DS can use normal WPA/WPA2 Wi-Fi." (batch 193), the DNS as the DS takes it (`066.042.113.101`, the config's dns_ip
  zero-padded; default the owner's value) "for Primary and Secondary DNS, with Auto-obtain DNS: No", "Select your
  system below for the steps." and "Bonus Data: The original gifts are back." Under it a select "Which system?": DS /
  DS Lite, DSi, 3DS / 2DS, melonDS, "Played on Wiimmfi or Nintendo WFC before?", "Other errors". A choice answers
  privately with the owner's numbered steps for that section (menu paths as written: "do NOT hit manual",
  "Advanced Setup > Connection 4, 5 or 6", "melonAP"); the private answer keeps the select. The Wiimmfi section has the
  restore steps with the config's restore_url and "If the page says it didn't work, message @totomam". Plaza and
  Modded play (TBA) are left out. The old hotspot, Delta and power-saving tips are gone.
- **One home**: /help "DNS and Wi-Fi" shows the same text and the same select; "Connection help" (also the panel's
  button) points to `/dns` (steps, and the Wiimmfi option for old friend codes) and `/error`. Its R-code lines are
  gone: players message the owner instead.
- **Owner contact**: config `owner_contact_name` (default `@totomam`), plain text, never a `<@id>` mention (that
  would show the server nickname); replies keep empty allowed_mentions; the bot never DMs. Player texts about
  friend-code restores, error 60000, lost or new profiles and other 23xxx errors name the owner, not a mod. Mod
  tools (/restore, ownership checks) are unchanged.
- **/error**: 20100-20103 and 20110 "DNS wrong or still on auto. Recheck the DNS."; 23502 "Usually DNS too. Recheck
  it first."; other 23xxx "Verify you have read the directions carefully (`/dns`), then message @totomam directly.";
  every 5xxxx row "Wi-Fi/router problem." (plus a new 50000-59999 row); 60000 the owner's restore steps and "No old
  friend code, or more than 24 hours passed? Message @totomam: they can move your old friend code for you, or set
  you up with a new profile."; 60001-60999 "message @totomam with the exact code". The DNS line on DNS codes shows
  `066.042.113.101`; numbered steps keep their numbers. Texts hold `{owner_contact}`, filled from the config.
- **Database**: the error_codes rows are updated at start (with the seed) only while a row still holds exactly the
  old built-in title and text and no mod edited it (`edited_by` empty): a mod's edit is never overwritten; running
  it again changes nothing. The new 50000-59999 row comes from the usual seed. No new table.
- **/h2h**: options `player` ("Player to compare against you", required) and `versus` ("Optional second player:
  compare player vs this player instead of you"), were `user` / `vs` (bulk overwrite replaces the old ones; nothing
  stored refers to them). Yourself as `player` without `versus`: "That's you. To compare two other players, add the
  **versus** option: select it after picking the first player." The same player twice: "Pick two different
  players." /help "Your data": "`/h2h player:@x` for you vs x · add `versus:@y` for x vs y."
- **What the bot keeps**: restore requests and ownership checks kept, IP addresses cleared after 1 year; game server:
  IP addresses cleared after 1 year; friend codes, names, battle reports and device IDs kept (matches wwfc batch 28).
- Tests: batch27_test.go (every section's phrases, the exact DNS, no emoji or mention, no hotspot/Delta/mod, length;
  the owner contact and no "mod" in restore/60000/23xxx player texts; /dns public with no pings, the select private
  and turning, the help card; /h2h self and same-player replies, options; retention text), batch27_db_test.go (the
  error_codes update: idempotent, edited rows untouched, /error through the bot), updated batch 14/17c/20 tests.
## Batch 26: cleaner /vivo Skills and More pages, no emoji (owner, 2026-12-13)
Owner: "Can you reformat the skills and other pages to be much cleaner?" (a phone screenshot of T-Rex's Skills page: a
text wall with a 3-line legend); "No emojis, they are cringe. Use only in game elements". Code: vivo.go, vivo_emoji.go.
- **Skills page**: one field per skill (inline=false, top-down on phones), no legend. Name `Tyrant's Roar` (no learn rank: the Rank select shows what is known at each rank); a status has its icon in front (data/ui/st_*.png);
  value two short lines: `200 FP · Power 176` (power left out for 0/1-power and utility skills), then the target and the effect in plain words (`1 enemy · Scare 40%`, `All enemies (AZ+SZ)`, `Allies ·
  heals from ally LP`, `1 teammate · Harden: raises Defense`), and `Counterable` only on damaging hits on
  enemies that can be countered. The team skill is its own field, `Team: Tyrant's Breath`.
- **Power at the selected rank** (owner: "Instead of giving the stat at rank 20 why not just have the number accurate
  to whatever level is selected? The default is 20"): one number per skill, the skill's power + the Attack at the
  card's rank and fossil (score 100), as the game's info panel shows it (= the data's shown_power_rank20 at rank 20
  with the default fossil; no team multiplier for team skills). The Rank and Fossil selects are on the Skills page too
  (`vivo:rank-skills:…`, `vivo:fossil-skills:…`) and re-render Skills; every button carries the rank and fossil, so
  they survive Stats → Skills → More → Stats. More has no selects. Skills footer: `Rank 20 · Gold fossil · Stats from
  the game data (FFC decomp project)` (plain text: footers can't show the game icons).
- **Only unlocked skills** (owner: "Hide skill that aren't unlocked"): the Skills page lists the skills with learn
  rank <= the selected rank (the game's rule, DinoBattle_CountUnlockedSkills); the team skill has no learn rank and
  always shows. Every dex row has a rank-1 skill. No note about hidden skills.
- **Power on every damaging skill** (owner: "Fix the powers not being shown at lower levels"): a skill shows a Power
  when it targets enemies and its damage value is at least 1 (Tyrant's Roar: base 1, all enemies, shows Power 38 at
  rank 1 and 110 at rank 20), at every rank, team skill included; heals, buffs and power-0 status/FP/LP skills show
  none. This matches the data's shown_power_rank20 for every skill.
- **Team skills** (the decomp's rules, StdDinoBattle_Run5.cpp:305-311, DinoBattle_GetTeamSkillDamageScale.c): the
  field reads `Team: Tyrant's Breath`, `280 FP · Power 174 / 104 / 52 (3 / 2 / 1 standing)`, the target/effect line.
  The stats card ends with `Team groups: 1, 6`. Shown power = min(9999, floor((power + Attack) x factor)) with the game's fixed point
  (4096 / 2458 / 1229 over 4096 for 3 / 2 / 1 vivosaurs standing, rounded to 1/4096 then the fraction dropped);
  Attack = rank stat + fossil bonus at score 100, at the card's rank and fossil. Team groups are the bits of
  creature_defs +0x5C (group N = bit N-1), numbers only (owner: "The groups just have a number not a name"); a team
  skill works when all three vivosaurs share a group. Tests: the three worked examples, the groups against the
  decomp's team_groups.tsv (testdata/) for all 204 rows, every team field within 2 lines and 200 characters at
  every rank and fossil.
- **Cross-check fixes** (paleo.gg on all 204 rows agrees with the data): Charge! (status param1 25 = the next attack
  does 250%) reads `Self · Charge: next attack 250%`; the ten abilities that start battles with a status have no
  description in the data, so More builds one from the status (`Sleepy: enters battle asleep.`, `Harden Plus:
  enters battle hardened (raised Defense).`, `Quicken Plus: … quickened (raised evasion).`, `Counter Plus: … ready to
  counter.`, `Enflame Plus S: … enflamed (raised Attack).`). Counter chances and the 12% instant KO stay as shown.
- **More page**: short fields: Ability; Super evolution (`→ T-Rex Lord (gold fossil)` / `from Chasmo (gold
  fossil)` / None); Growth (one line, with the game's stat icons when the emojis exist); Immune to (only if any);
  Era · Diet · Length (one line, the parts known); Found at (dig site or how to obtain it); Dex (at most 2
  sentences). The ≈ footnote moves to the footer and appears only when an ≈-marked immunity is shown.
- **No Unicode emoji** on any /vivo page: only the game's 13 icons as application emojis; without them, the plain
  words (LP, Atk, Def, Acc, Spd, Rank, the element). Arrows (↑ ↓ →) and "·" stay (punctuation).
- **Fossil select**: `Gold`, `Silver (arms)`; the ≈ on the silver part names stays only on the Stats page's fossil
  line. The Stats page is otherwise unchanged (its ❤️/⚔️… fallback labels are gone with the emoji rule).
- **Dropped**: the Skills legend; the "counterable (not by Auto Counter)" nuances (only "Counterable" for
  damaging hits); the More page's museum line and the item name "Miraculous Fossil Rock" / "a silver fossil turns it
  back" (the field says "gold fossil"); dex text past 2 sentences.
- Tests: batch25_test.go TestBatch26Pages (every dex row x 3 pages x emojis on/off: limits, Skills/More as fields of at
  most 3 lines and 200 characters, names at most 256, no description or model image there, no character in the Unicode
  emoji ranges anywhere incl. the components; the plain-word rewrites), the updated render and command tests.

## Batch 29: three channels, nine player commands, one mod command (owner, 2026-12-13)
Owner: "I like all your suggestions, but keep code and tierlist". Code: zmod_groups.go, consolidate.go,
setup_channels.go, panel.go, status.go, sticky.go, bot.go, profile_card.go, features.go, help_card.go, guilds.go.
Owner rules hold: no DMs, no IPs or locations, self-hosted, no privileged intents; pings only in the home server and
opt-in roles; no emoji in the new or changed texts; "Select" for buttons.
- **Channels: 9 → 3** (`/mod setup create-channels`, every server alike, in the "FFC BOT" category):
  - **#start-here** (public, read-only): the Get-started panel, the channel's one sticky message. It now shows the
    live line "N online · M battling" (edited when it changes; the separate status embed is optional and not
    created) and a **Leaderboard** button (the leaderboard, privately). The live leaderboard is optional and not
    created; the status channel-name rename stays an optional setting.
  - **#battles** (public, read-only): battle_channel, links_channel (link announcements), leaderboard_channel (weekly
    leaderboard, highlights, season recap), tournament_channel (brackets, private set threads), lfb_channel (the
    board, the sticky message, and its ping line). The bot gets the thread bits here, and Mention All Roles where the
    board pings.
  - **#mod** (mods only): modqueue_channel (disputes), log_channel, mod_dashboard, now the sticky message of #mod
    (sticky.go: a dispute or mod-log post moves it to the bottom like the board).
  - Each setting may still point anywhere (`/mod setup channels`); several sticky messages in one channel all move.
- **Migration**: `/mod setup consolidate` (Manage Server) previews "links, status, leaderboard → #start-here;
  battle-reports, looking-for-battle, tournaments → #battles; mod-queue, mod-log, mod-dashboard → #mod" with Move /
  Cancel (15 minutes, the asking admin only). Move reuses #start-here, #battles and #mod in the FFC BOT category or
  creates them (same permissions as create_channels), points every setting at them, posts the panel, the board and
  the dashboard there (old copies removed), turns off the status embed and the live leaderboard (their messages
  removed), writes one mod-log line, and lists the old channels the admin can delete. The bot never deletes a channel.
- **Player commands: 15 → 9**: /link, /code, /profile, /leaderboard, /vivo, /tierlist, /tournament, /help, /settings.
  - /profile `player:@x`: their profile, plus your record against them privately; `versus:@y`: x vs y (the batch 27
    wording; the same player twice: "Pick two different players."). Your own /profile adds, privately, the matches
    waiting for your score with **Report #n** buttons (was /reports).
  - /help `error:<code>`: the /error answer (public, no pings, its own cooldown). The "Connection help" topic is the
    batch 27 /dns content with the system select (one home; old "DNS and Wi-Fi" buttons open it). The "Explain FFC
    error" context menu stays.
  - /settings `unlink:<friend code>` (autocomplete) and `forget_me:True`, each on its own, with their confirm steps.
- **Mod commands: 5 → 1**: /mod with groups `match` (was /match), `restore` (was /restore), `tournament` (was
  /tournament-admin), `setup` (was /setup: `channels`, `create_channels`, `consolidate`) next to the existing
  subcommands (13 entries; at most 25 options at every level). Default permission Manage Messages; setup still
  needs Manage Server (CanSetup). A group interaction is rewritten to the old command's shape first, so handlers,
  cooldowns and autocomplete are unchanged.
  Batch 31: /mod stays at Manage Messages. Discord's default permission is per command (not per subcommand) and
  needs all of its bits, so it can't say "Manage Messages or Manage Server": an admin with Manage Server but not
  Manage Messages (and not Administrator) doesn't see /mod; /help mods tells them to allow /mod for their role under
  Server Settings > Integrations, or to add Manage Messages. No default would put /mod in every player's list.
- Removed commands disappear through the bulk overwrite. Every text naming them now names the new place (panel,
  help, rules post, error texts, data policy, tournament and restore texts, the mod log).
- **Database**: no schema change; consolidate rewrites guild_settings and the meta keys it already used.
- Tests: batch29_test.go (group unwrapping and routing with the mod and Manage Server gates, autocomplete through a
  group; /help error and its cooldown, /help connection, /settings forget_me and unlink, /profile versus; the panel's
  status line, Leaderboard button, refresh on change and no emoji; the layout mapping and one sticky per channel; the
  consolidate preview), batch29_db_test.go (consolidate end to end: settings, metas, old copies removed, old channels
  listed, none deleted, no pings, idempotent second run; the dashboard sticky in #mod), TestCommandList (9 + 1 and
  every group), the batch 18 create_channels tests for the three channels.

## No Unicode emoji; in-game UI icons (owner, 2026-12-14)

Owner: "No emojis, they are cringe. Use only in game elements". The bot's text (messages, embeds, buttons, select
options, role and channel names, the mod log) has no Unicode emoji; the quotes in the older sections above show the
text as it was then. Where an emoji carried meaning, the words now carry it ("Note: ..." for a warning, "Agree",
"Champion:", "(new)" on the leaderboard, "@A drew 2–2 vs @B"); decoration is gone.

- **Game icons only.** The /vivo stat and element icons stay (vivo_emoji.go). `ui_icons.go` adds named in-game UI
  icons (ui_cross, ui_warn, ui_info, ui_trophy, ui_crown, ui_first, ui_second, ui_third, ui_vs, ui_timer, ui_star,
  ui_up, ui_down, ui_friend, ui_online, ui_lock, ui_restore, ui_new). Each works on its own: a `data/ui/<key>.png`
  is uploaded at start as the application emoji `ffc_<key>` and shown in front of its text; without art the text
  reads the same, with nothing in front. Batch 36 ships the art (data/ui/README.md lists which key has which file);
  ui_crown, ui_friend and ui_online have none (words only).
- **Check mark** (batch 36, owner): `ui_check` is the plain text check mark ✓ (U+2713), never an upload: "✓ **Agree**",
  "✓ OK". Buttons get it at the start of the label ("✓ Agree: Nate 3–2 Tyra", within 80 characters), not as a button
  emoji. The emoji policy allows U+2713 and only that code point.
- **New players** (batch 36): the leaderboard's "(new)" mark and its legend, and the profile's "Provisional" line,
  show the game's NEW icon (ui_new) when it is uploaded, else "(new)" / nothing as before.
- **Win/Draw banners** (batch 36, owner): not inline icons (unreadable at 22 px); the keys ui_win/ui_draw/ui_lose are
  gone. The banners are the result card's thumbnail instead (see "Result cards").
- **Linked role.** The role is "Linked"; a config that still says "Linked ✅" is used without the emoji. The role the
  bot made under the old name is renamed in place through the API (by its stored id); if the id is lost, a plain role
  (no permissions, not managed) named "Linked" or "Linked ✅" is taken over instead of making a second one.
- **Status channel name**: "N online".
- Kept (plain symbols, not emoji): · — – → ↑ ↓ ↳ • … ≈ − ± ★, the bars ━ ▰ ▱ ▾ and the ◀ ▶ pager buttons.
- `emoji_policy_test.go` fails on any emoji in a string or rune literal of the bot, in the shipped data, or in any
  request the tests send to the fake Discord.

## Result cards (batch 36, owner, 2026-12-15)

A finished battle's public post is a card (embed) with the game's Win or Draw banner as the thumbnail
(result_card.go):

- Content: the post's head line, "**@Nate vs @Tyra** · <time> · 12 min · `#7`" (with the tournament or daily-limit
  label above it as before). The same allowed mentions and the same home-server rule: the mentions are in the
  content, embeds never ping.
- Card title "#7 · rated" ("· tournament", "· not rated", or just "#7" while the rating replay is pending);
  text "@Nate won **3–2** vs @Tyra" and "Nate 1512 ↑12 · Tyra 1488 ↓12" (the ui_up/ui_down icons when uploaded),
  or why it isn't rated; the modded-ROM Dispute line and "Entered by a mod." stay on the card.
- Thumbnail: the banner `data/ui/card_win.png` / `card_draw.png`, uploaded at start as the application emoji
  `ffc_card_win` / `ffc_card_draw` (per key, a failure only leaves that banner out) and linked by its CDN URL
  `https://cdn.discordapp.com/emojis/<id>.png`. No banner: no thumbnail. The Lose banner is not used.
- Pending, waiting, disputed, voided, expired, skipped and didn't-finish posts stay text; an edit to such a state
  removes the card (a void after a final). The buttons are unchanged.

## Batch 36: red-team fixes (2026-12-14 report, owner-approved)

- **Head mods only** (isHeadMod; refusal "Only head mods can do this."): `/mod transfer` (red-team patch),
  `/mod unlink-player` on someone else (a mod can unlink themselves), `/match create`, `/match set-score|void` of a
  session in another server's tournament set (a plain mod of the tournament's own server still can), `/mod export`,
  `/mod error-edit` (command and form; `error-list` stays open), and resolving one's own restore (an ownership check
  of the R-code names the mod as the player, or the target profile is linked to the mod; also from the dashboard).
  With no `head_mod_role` configured, the main server's mod role counts as head mod (batch 21), so a one-server setup
  sees no change. Plain mods keep reports, disputes, restore list/check/dismiss/undo, tiers and the rest.
- **Names**: escapeName drops Unicode format characters (bidi overrides, zero-width), red-team patch.
- **/tierlist**: the image is uploaded once; the CDN URL of that post's attachment is kept in meta `tier_image_url`
  (with the image version) and later answers embed it without a file. A new image, a URL expiring within 2 h, or a
  failed answer by URL uploads again. One upload at a time (the others wait up to 30 s, then use its URL).
- **Tournaments**: a set reopened by a void is playable from now with a fresh deadline, Ready cleared, flags and
  reminders reset. Ready on a tournament that isn't running is refused ("This tournament is over: nothing to get
  ready for."), so a cancelled tournament's archived threads stay archived. Sign up asks the game server (profiles,
  ban list) before taking the bot-wide lock.
- **Recover**: every background loop run, the board and dashboard timers and the background refreshes go through
  `safely` (safely.go): a panic is logged with its stack and the bot runs on.
- **forget_me** unlinks with the player's own unlink (mod=false).
- **Restore confirm** buttons carry their time and expire after 15 minutes (older buttons count as expired).
- **Link steps**: "• Only add a code that `/link` gave you. Never add a code someone else sends you." (the two closing
  bullets merged: still 7 lines).
- **/error 91010** (owner's text, that code only), seeded with ON CONFLICT DO NOTHING (a mod's row stays).
- Regression tests: rt_mod_overreach_db_test.go, rt_tourn_crossserver_db_test.go, rt_tourn_joinlock_db_test.go,
  rt_tourn_reopen_test.go, rt_ux_tierimage_mem_test.go, rt_ux_bidi_test.go, safely_test.go, batch36_test.go,
  batch36_db_test.go.

## Batch 38: counts for the dashboard, "Busiest", regulars, head-mod restores (owner-approved, 2026-12-15)

From the 2026-12-15 data review ("New data to collect / BOT" and the insights). Everything collected is counts:
no Discord id, name, friend code or typed text in the new tables or in an event's data. `/help` > What the bot
keeps says so ("Counts (commands, board/tournament steps, online per hour; never who)").

- **Command and button use** (`usage_daily`, batch38_usage.go): per server day (06:00 America/New_York reset) and
  kind: `command` = the command with its group and subcommand ("mod restore resolve"), `button` / `modal` = the
  custom id's leading plain words ("lfb:on", "rep"; a part with a digit ends it, so match and user ids never get in),
  `error_code` = the code looked up with `/help error` or `/error` (a code with fix steps or any 5-digit code, else
  "other"). Kept in memory and added every minute and at shutdown.
- **Coverage** (`coverage_daily`): every connected session the battle poller reads, linked or not, counted once (after
  the cursor moves past it) by how many of its two players are linked: `linked0`, `linked1`, `linked2`. Sessions
  under 2 minutes and banned ones count too (the bot's own posts skip them).
- **Events** (`bot_events.data`, JSON): `lfb_joined` {tier: "any" | "<label> tier" | "other"} (a typed tier is never
  stored), `lfb_stopped` / `lfb_expired` {wait_min: minutes on the board}, `lfb_battle` {wait_min: joining -> the
  session's start}; `t_signup`, `t_checkin` (once per player) {tournament}; `t_noshow` {tournament, set, double};
  `t_set_start` {tournament, set, round, bracket}; `t_set_done` (decided by play) {tournament, set, games, sessions,
  play_s, open_min}; `calib` (match_id) {games, duration_s}: every time a session becomes final, and again after a
  mod's score correction (use the latest per match). Tournament events carry the server in `guild_id`.
- **Busiest** (batch38_besttime.go): the status poll's online count (every minute) is averaged per hour in New York
  time and kept in meta `online_hourly` (14 days; written when the hour changes). The weekly post's highlights get
  "**Busiest:** 9–11 PM ET (last 7 days)": the two hours with the most players on average over the last 7 days. Shown
  only when every hour was sampled on 5+ of those days and the busiest hours average 1+ player. (The bot API has live
  counts only; an hourly history is admin-only on the game server, so the bot keeps its own.)
- **Regulars gone quiet** (batch38_regulars.go): a regular is a linked account with playtime on 3+ server days; quiet
  = no playtime for 5+ days. The mod dashboard shows "Regulars not seen 5+ days: N" (a count). `/mod regulars` (head
  mods, private, no pings, 5 lines) lists them longest-away first with their last day, to nudge them in the server.
  Read from the game server (one playtime call per linked player) at most once an hour; memory only.
- **Restore resolve: head mods only** (batch 21 builder note): `/mod restore resolve`, its Confirm button and the
  dashboard's "Resolve onto" refuse every other mod with "Only head mods can do this." (was: only their own restore).
  list, check, dismiss and undo stay open to mods.
- **"Your friend is online": not built.** The bot can't tell WHO is online: the bot API gives counts only, and
  per-profile online state is admin-only on the game server (a server change, outside this bot-only batch). A board
  line about players who are already listed on the board by name adds little. Revisit with a server-side count of
  "online pairs who have battled before" (counts only) in a server batch.

### Dashboard queries (bot database, read-only)
```sql
-- 1. Command, button and form use per day; /help error codes
SELECT day, kind, name, n FROM usage_daily WHERE day >= current_date - 30 ORDER BY day, kind, n DESC;
SELECT name AS code, sum(n) AS lookups FROM usage_daily WHERE kind = 'error_code' AND day >= current_date - 30
  GROUP BY name ORDER BY lookups DESC;
-- 2. Coverage: sessions by linked players
SELECT day, linked0, linked1, linked2, linked0 + linked1 + linked2 AS sessions,
  round(100.0 * linked2 / NULLIF(linked0 + linked1 + linked2, 0), 1) AS pct_both_linked FROM coverage_daily ORDER BY day;
-- 3. Looking for battle (server day = New York time minus 6 h)
SELECT ((at AT TIME ZONE 'America/New_York') - interval '6 hours')::date AS day, kind, count(*) AS n,
  round(avg((data->>'wait_min')::numeric), 1) AS avg_wait_min
  FROM bot_events WHERE kind IN ('lfb_joined', 'lfb_stopped', 'lfb_expired', 'lfb_battle') GROUP BY 1, 2 ORDER BY 1, 2;
SELECT data->>'tier' AS tier, count(*) FROM bot_events WHERE kind = 'lfb_joined' GROUP BY 1 ORDER BY 2 DESC;
-- 4. Tournament flow
SELECT (data->>'tournament')::bigint AS tournament, kind, count(*) AS n FROM bot_events
  WHERE kind IN ('t_signup', 't_checkin', 't_noshow', 't_set_start', 't_set_done') GROUP BY 1, 2 ORDER BY 1, 2;
SELECT (data->>'tournament')::bigint AS tournament, count(*) AS sets, round(avg((data->>'games')::int), 1) AS avg_games,
  round(avg((data->>'play_s')::int) / 60.0, 1) AS avg_play_min, round(avg((data->>'open_min')::int), 0) AS avg_open_min
  FROM bot_events WHERE kind = 't_set_done' GROUP BY 1 ORDER BY 1;
-- 5. Minutes per battle from final sessions (latest calib row per match that is still final)
WITH c AS (SELECT DISTINCT ON (e.match_id) e.match_id, (e.data->>'games')::int AS games, (e.data->>'duration_s')::int AS duration_s
  FROM bot_events e JOIN matches m ON m.id = e.match_id
  WHERE e.kind = 'calib' AND m.state = 'final' AND e.at >= now() - interval '30 days' ORDER BY e.match_id, e.id DESC)
SELECT count(*) AS sessions, sum(games) AS battles,
  round(sum(duration_s)::numeric / NULLIF(sum(games), 0) / 60, 1) AS min_per_battle FROM c;
--    the same pairs for sessions finalised before batch 38 (straight from matches):
SELECT id, split_part(substr(outcome, 2), '-', 1)::int + split_part(outcome, '-', 2)::int
  + split_part(outcome, '-', 3)::int AS games, duration_s FROM matches WHERE state = 'final' AND outcome LIKE 's%';
-- 7. Online samples per hour (New York time)
SELECT j.hour, (j.v->>'s')::int AS sum_online, (j.v->>'n')::int AS samples
  FROM meta, jsonb_each(meta.value::jsonb) AS j(hour, v) WHERE meta.key = 'online_hourly' ORDER BY j.hour;
```
Tests: batch38_usage_test.go, batch38_coverage_test.go, batch38_lfb_test.go, batch38_tourn_test.go, batch38_calib_test.go,
batch38_besttime_test.go, batch38_regulars_test.go, batch38_restore_test.go, batch38_policy_test.go (the …Postgres ones need
FFCBOT_TEST_PG).

## Batch 42: anti-alt rating protection (owner @totomam, "Do 1-4", 2026-12-15; rules42.go)

- Same console or same home connection (the game server's `same_console` / `same_network` booleans, IPv4 /24 or IPv6 /64 at reservation): posted, reportable, **unrated** ("you two played from the same console or home connection. A mod can allow this pair"). `/mod rating allow-pair|remove-pair a b` (any mod, mod log) lifts only this rule.
- Weekly pair cap: **8** rated matches per pair in 7 server days (`pair_weekly_rated`), on top of 3 a day / 20 a day; over it: "you two reached this week's limit".
- Established = rated matches of **10+ min** (`established_min_minutes`) vs **5** different players (`established_opponents`), counted from all history. Only established players are on every leaderboard view, get a rating-tier role or count as #1 for the Beat #1 badge; /profile shows "New: on the leaderboard after rated games vs 5 different players (3/5)".
- Vs a player who isn't established, an established player's change is scaled to **25%** (`unestablished_opponent_factor`), gains and losses; the new player's own change stays whole. Only for sessions started after the deploy (meta `rules42_scale_from`); the card says "Rating change reduced: Tyra is still new (vs 3/5 different players)".
- Schema (additive): matches `same_origin`, `new_side`, `new_opps`, `new_need`; ratings `opponents`; table `rating_allowed_pairs`. The mod dashboard and the weekly integrity summary count same console / connection matches.

## Batch 43: the mod section, simplified; /admin for the owner (owner @totomam, 2026-12-15)
Moderation and server matters are separate: mods get moderation and basic troubleshooting only. This section supersedes the command lists of the earlier sections.

- **`/mod`** (Manage Messages; the bot's checks stay the gate): moderation only.
  - `match fix-score` (Fix a match's score), `match cancel` (Cancel a match: it stops counting, within 7 days),
    `match enter` (Enter a match the server missed; head mods). Were `set-score`, `void` and `create`; the old names
    still work for anything that sends them.
  - `restore list|resolve|dismiss|undo|check` (friend-code restore requests), `tournament ...`,
    `rating allow-pair|remove-pair` (batch 42), `tier-set`, `tier-remove`, `tier-image` (the tier list in all its
    parts stays the mods'), `unlink-player` (a player asks to unlink a game).
- **`/admin`** (admin43.go; DefaultMemberPermissions Administrator, so mods don't see it): `export`, `stats`,
  `transfer`, `regulars`, `error-edit`, `error-list`, `setup channels|create_channels|consolidate`. The bot checks
  again: Administrator in the main server (the config's legacy "main" guild, else the first one listed), or that
  server's owner. The /admin interaction is refused before it is read, and each moved handler (and its confirm
  buttons and the error form) checks again, so an old `/mod export` registration can't reach it. The handlers are the
  old ones; `unwrapAdmin` turns `/admin <sub>` into `/mod <sub>` and `/admin setup <sub>` into the old /setup.
- **Nothing about the server or the bot in Discord.** The start line, game-server API/database failures and
  recoveries, refused or done config reloads and missing bot permissions (threads, roles, events) are journal lines
  (`log.Printf`) only. So are the owner's /admin actions ("owner action: …": export, transfer and its undo line,
  error-edit, setup channels / create_channels / consolidate; stats, error-list and regulars only answer). The mod
  log keeps the moderation entries (decisions, cancels, entered matches, restores, allow-pair, tier changes, unlinks,
  forget-me requests, season rollovers, bans, tournament actions, the weekly integrity summary). The status
  embed and the bot's presence show "Game server: online/offline" and the player counts only (no database state,
  uptime, version or room count).
- **Mod dashboard**: nothing to do = "**Mod dashboard** / Nothing needs you right now." and the **How to mod**
  button. Otherwise "**Mod dashboard · N things need you**" and only the non-empty sections: Score disagreements,
  Tournament matches needing a decision, Neither player showed up, Friend-code restore requests, Suspicious matches
  (plain sentences from the integrity flags). One plain line per item (names, how long ago; no match numbers,
  profile numbers or R-codes), a **Decide score: A vs B**, **Decide tournament: A vs B** or **Review** button each. The regulars count and the "Updated …" line
  are gone (regulars: `/admin regulars`).
- **Decisions in plain words**: "Nate's score (3–1) is right" / "Tyra's score (2–3) is right" / "Cancel the match"
  (mod queue and dashboard); tournament matches: "Nate wins" / "Tyra wins"; restores: "Give the old friend code to
  this save" (then a confirm, head mods) / "Not theirs: close the request" (a dismiss; the player can ask again).
- **How to mod** (features_guide.go HowToModEmbed, replaces "Mod features"): by situation, one action each; a
  "Helping players" part (connecting, error codes, linking, missing match posts, lost friend codes) and "Ask
  @totomam" (server down, bans, the server or the bot). `/help` → For mods is the short version.
- **NEW mark**: gone from every leaderboard view (/leaderboard, the live board, the weekly post), legend included:
  only established players are listed, so it could never show. /profile keeps "New: …" with the NEW icon, by
  rules42.go `Established` (the configured `established_opponents`).

## Batch 44: a rating per tier, plus the combined one (owner @totomam, 2026-12-16; tiers44.go)
Owner: "Can we make separate elo leaderboards for each tier and one combined one?" and "The tier letters, the
achievement for being the top of the leaderboard is only for the combined leaderboard".

- **Tiers** (`FormatTiers`, one list): S+, S, A, B, C, D, E, F. The tier list's odd values (Nigo, D*) are not formats.
- **Reporting.** Report score's private who-won card gets a second row, a select with **No tier (combined only)** and
  the 8 tiers. It starts with the player's own earlier tier, else the other player's reported tier, else the tier
  both players were looking for on the board when the session started (`matches.board_tier`, read before the
  battle takes them off the board; an entry that ran out during a long session can't prefill). Picking a tier
  redraws the card; I won / They won / Even / Add battle counts carry it, the score form's title names it
  ("Battle counts (A tier)"). Tournament sets have no tier. The card (owner: plain and short): "**Who won?**",
  "Tier: **A** (from the board)" or "Tier: **none**: pick one below if you played a tier.", "-# You can add the
  battle counts after."; the select says "No tier", "S+" … "F". "More battle wins = won" is gone everywhere (the
  card, /help Rating: "One change per match. Same number of wins = a draw."). The mismatch post ends "They don't
  match: select ✓ Agree or Report score. A mod decides <time> otherwise."
- **The tier is part of the claim** (`s3-1-0/A`), so Agree means score and tier ("✓ Agree: Nate 3–1 Tyra · A tier",
  the tier never cut), and a different tier is a mismatch like a different score: "Same score, different tier",
  Fix mine / Send to mods / the window, then the mods' Decide: "Nate's report (3–1, A tier) is right" / "Tyra's
  report (3–1, no tier) is right"; the dashboard says "reported different tiers". Without any tier the batch 43
  labels are unchanged. A pick adopts the other's claim only with the same tier.
- **Ratings** (elo.go): every rated match moves the combined rating as before; one with a tier also moves that
  tier's (`PlayerRating.Tiers`), same K rules by the tier's rated matches. Rated or not is decided once per match
  (caps, same console / network with allowed pairs, tournaments, frozen status): a match counts once against every
  cap, and a capped match is unrated everywhere. Established per tier = rated 10+ min matches vs 5 different
  players in that tier (that tier's board, and the 25% scaling of that tier's rating); combined keeps combined
  status. The replay rebuilds both deterministically; old history has no tier, so every tier starts empty. Seasons
  never reset ratings, so tier ratings don't reset either.
- **Leaderboards**: `/leaderboard tier:` Combined (default) or a tier; a tier board lists players established in that
  tier ("**FFC leaderboard · A tier**", footer "Rated A tier matches vs 5 different players"); the buttons and sort
  keep the tier. The live board shows combined; the weekly post adds "A tier: #1 Nate" per tier with a rated match
  in the last 7 days (left out if the rows are too long for the footer to fit).
- **/profile**: "Tiers: A 1032 · B 1010 (new 2/5)" under the record (tiers with a rated match). Head-to-head stays
  combined. The result card's title gets " · A tier" and a rated tier match a line "A tier: Nate 1016 ↑16 · Tyra
  984 ↓16".
- **Combined only**: the Beat #1 badge, the rating-tier roles (Bronze/Silver/…), tournament seeding. Level roles
  unchanged.
- **Mods**: `/mod match fix-score` and `enter` get an optional `tier` (No tier or a tier; left out on fix-score =
  keep the match's tier, else the tier both reports name). How to mod: "A match has the wrong tier → fix-score with
  the same score and the right tier". /help Rating and the Features list get one line each (the Rating topic's
  other lines were shortened to stay within 600 characters).
- **Export** (`/admin export`): sessions CSV gains `tier`, `tier_delta_a`, `tier_delta_b`; a third file
  `ffc-tier-ratings.csv` (discord_id, tier, rating, rated_sessions, wins, losses, draws, opponents, last_rated_at).
- **Schema** (store_batch44.go, additive): matches `tier`, `board_tier`, `tier_delta_a/b`, `tier_after_a/b`; table
  `ratings_tier (discord_id, tier, rating, rated, wins, losses, draws, opponents, last_rated_at; PK discord_id,
  tier)`, rewritten with `ratings` by every replay (a separate table so every reader of the combined rating is
  unchanged). Each side's claimed tier lives in `claim_a` / `claim_b`. A transfer or forget-me drops the old
  account's tier rows. No game-server change.
- Tests: batch44_test.go, batch44_db_test.go.

## Install (ops, on ffc-wfc)
1. Game server: release with the server part, then in `/opt/wfc/config.xml`
   `<discordBot><enabled>true</enabled><apiKeyPath>/etc/ffc/bot-api-key</apiKeyPath></discordBot>` and
   `sudo mkdir -p /etc/ffc; sudo sh -c 'umask 077; openssl rand -hex 32 > /etc/ffc/bot-api-key'`;
   `sudo chown root:wwfc /etc/ffc/bot-api-key; sudo chmod 640 /etc/ffc/bot-api-key; sudo chmod 750 /etc/ffc; sudo chgrp wwfc /etc/ffc`
   (wwfc reads the key; the bot gets it through LoadCredential), restart wwfc at a quiet time.
2. Database: `sudo -u postgres createuser ffcbot && sudo -u postgres createdb -O ffcbot ffcbot` (peer auth over the
   Unix socket, no password; the bot user cannot reach the game database).
3. User + binary: `sudo useradd --system --no-create-home --shell /usr/sbin/nologin ffcbot`;
   `cd ffcbot && go build -trimpath -o ffcbot . && sudo install -D -o root -g root -m 755 ffcbot /opt/ffcbot/ffcbot`.
4. Config: `sudo install -D -o root -g ffcbot -m 640 ffcbot.example.json /etc/ffcbot/ffcbot.json` (edit it; the ids
   in the example are made up). The token stays root-only at `/etc/ffc/discord-token` (LoadCredential).
5. Check without connecting to Discord:
   `sudo systemd-run --pipe --wait -p User=ffcbot -p LoadCredential=discord-token:/etc/ffc/discord-token -p LoadCredential=bot-api-key:/etc/ffc/bot-api-key /opt/ffcbot/ffcbot -check`
6. `sudo install -m 644 ../deploy/ffcbot.service /etc/systemd/system/ && sudo systemctl daemon-reload && sudo systemctl enable --now ffcbot`;
   `journalctl -u ffcbot -f`.
Rollback: `sudo systemctl disable --now ffcbot`; set `<enabled>false</enabled>` and restart wwfc (tables stay, unused).

## Tests
`go test ./...` (batches 21 and 22: see their sections; unit: score form/claims, report state machine, per-session Elo with draws and the pair/player caps,
server day incl. DST dates, weekly post zone, levels, permissions, rendering, config, main/offshoot posting and permissions,
double elimination incl. byes/reset/forfeits, Swiss pairing and Buchholz, set decisions, deadlines; v2: late and
expired answers, modded results and disputes, reminders, frozen caps, set recompute and rollback, bounded Swiss
pairing, check-in, leaderboard pages, head-to-head, profile extras, CSV export; batch 14: error table and lookups,
/error and /dns public no-ping replies, config keys, inactivity window, integrity
flags, watchdog detection, status embed edited in place / re-posted when deleted / main server only; no-show actions
and tick, round robin schedule/standings/drops, the bracket embed's limits, Swiss and double-elimination edge cases;
batch 16: mismatch flow and ✅ Agree, cap kinds, cooldowns, help topics, the command list, deferred
answers, waiting reports and the 48 h window, forget-me re-render, transfer confirm, season-end posts, ban fallback,
own-match refusals; batch 17a: /link anywhere and the read-back, the panel (posted, re-posted, private
answers), who-won picks and the flow through the post, Report buttons, short-match counts, the profile card and
More stats, cap warnings, level roles renamed back in place, leaderboard sorts and buttons, the live leaderboard's
debounce and re-post, the help card, the linked role (most against a fake Discord and game server; the database ones need FFCBOT_TEST_PG);
batch 17b: the looking-for-battle board (post, edits, 15-minute ping limit, allowed_mentions role-only, offshoot
without pings, profile menu, expiry, battle removal, forget-me), status field and rename limit, rematch (players only,
main-server ping only, one per post, too old), achievements (each badge, repeatable, first run unannounced, transfer
and forget-me), weekly highlights (no pings, hidden players out), season recap (limits, no pings, retry), tier roles
(off by default, unmentionable, opt-out, forget-me), context menus (private, one defer), mod-edited error codes (seed
idempotent, edit, list, mod log, fallback);
restore reviews against a fake game
server and a fake Discord: main-server-mod gate, confirm buttons, ephemeral replies, mod log without friend codes or
candidates, no DMs; ownership checks: mod-only Check edited in place until verified or expired, with
nothing mod-only in the public post, checks in the review list and resolve prompt, no DMs). Store tests:
`FFCBOT_TEST_PG=postgres://user:pass@host:port/throwawaydb go test -run Postgres ./...` (wipes that database's tables).

## Batch 193: Wi-Fi steps for a DSi and a 3DS
The game is DSi-enhanced, so a DSi or 3DS can use WPA/WPA2 Wi-Fi; only a DS or DS Lite needs open or WEP. `/dns` and `/help`:
DSi = Advanced Setup, Connection 4, 5 or 6 (1-3 only do open or WEP); 3DS = Connection Settings (the big button), not Nintendo DS
Connections. 003-xxxx = the 3DS's own connection test: recheck the DNS there. 52xxx and 53xxx point to the DNS. Error rows nobody
edited move to the new text at the first use after an update (`UpdateWiFiTexts`). The server's `/ffc/errors` and `/ffc/crossplay` say the same.

## Batch 197: texts checked against the code
- Panel and `/help`: connect once, link, battle; what Casual and Ranked mean; the score the game server saw instead of "report who won".
- `/help` Rating shows the configured limits. How to mod: the common situations first, what the roles mean.
- **Error texts**: `UpdateErrorTexts` gives every row of `error_codes` without an editor the built-in title, text, DNS flag and source at
  the first use after a start. A changed text in `errorcodes.go` needs nothing else. Rows a mod edited stay.
- `/vivo`: what a tier and the team groups mean, the ranks of later skills. The name list also finds "trex".
- `/vivo` buttons and menus: the person who used the command turns the public card itself; anybody else gets a private copy that turns in place.
- Deleting your data takes the Battle pings role too. The transfer prompt has **Don't move it**.
- `/admin export`: `ffc-matches.csv` (was `ffc-sessions.csv`), columns `match` and `rated_matches`.

## Batch 198: tournaments can be changed at any time
- **The bracket follows from the results** (`tournament_settle.go`, pure): every change is an operation (`TOp`) on a copy of the tournament (`PlanChange`), then
  `Settle` works out who plays whom, the rounds and the champion. Nothing is refused because it is "too late", also after the end.
  - Double elimination: a set whose two players stay the same keeps its result. A set that gets other players is opened again; its old result goes to
    `tournament_matches.history` and comes back when a later correction gives it the same two players.
  - Swiss: played sets stay, points and champion follow. The newest round is paired again while nothing in it was played, or taken back while an earlier set is open.
  - Round robin: only the points change; a round that was opened too early is taken back in the same way.
- **What a mod sees** (`tournament_change.go`): the prompt lists what else changes (`PlanLines`); its Yes carries a hash of that list, so a Yes to something else asks again.
- **Undo** without a time limit for everything in a tournament (results, players, seeds, settings, check-in, start, cancel). An undo has its own Undo. What was changed since stays.
- Late entries: a free place, or an extra set before somebody's first set (its loser goes to the losers bracket); round robin: a set against everybody; Swiss: the next round.
- A second grand final when the losers-bracket player wins the first, unless the tournament's settings say one is enough; a bracket that runs without one gets it. `bracket_reset` isn't used.
- Swiss ties: the set between the tied players (more than two: when all of them met), battles won, rating. Opponents' points decide nothing any more.
- Ready only on sets with a time limit. `/tournament drop` is gone (`/tournament leave`).
- After an undo or a correction two tournaments of a server can run at once: buttons carry the tournament's number, the card has **Another tournament…**.
- Mods may run a tournament they play in, their own sets too.
- **Undo** is on the mod's private answer as well (`withUndo`); every answer and every "no" (`x59:kt`) leads back to that tournament's card. Notes for the mods have **Decide set** or
  **Open the tournament** (`modQueueNote` takes buttons). A player who leaves after the start is a mod action without a mod, so that **Undo** puts them back.
- A start time doesn't start anything: when it comes, the mods get one note (`signupsClosed`, meta `start_due:<tournament>`).
- **Every rule is a setting** (`tournament_rules.go`): a new tournament has 5 days per set and otherwise the usual rules; **More options…** on the create and edit card has the rest in
  groups. `tOptions` is the one list: its label, values, limits, how it is typed, and what the cards say when it isn't usual. Edits, the change list and Undo go through it, so a new
  setting is one entry (and a field of `TRules`, column `tournaments.rules`, where the zero value is the usual rule: tournaments of before keep theirs).
- With **Who starts it: It starts by itself** a tournament starts at its start time, or else its sign-up deadline; check-in opens that much earlier and closes the sign-ups
  (`TConfSnap.schedule` is the one place for the times that are shown). Only a time that was ahead when it was set counts (`auto_from`: an edit of it, or the undo of a start). If it
  can't start, the mods get a note, once (meta `auto_start:<tournament>`).
- The undo of a start, a check-in or a cancel takes back the bracket and the state only (`restoreFull`): who left since stays out, people and settings that came since stay. An undo
  without any effect is refused and stays usable (`undoTournamentLines`).
- A set that was decided before the best of was edited keeps the one it was played with (`TMatch.Bo`).
- `/mod tournament`: only `create` (its one option is the name; the card asks the rest), `manage` and `export`. `start`, `forfeit`, `set-result`, `next-round` and `cancel`
  are gone: the card does all of it. A Discord that still shows them gets the card (`goneTournamentSubs`). Menus with more than 25 players or sets have pages.

## Batch 198: easier for players
- **Linking**: a code whose check part fits neither game gets a warning (`friendCodeTypo`), never a refusal. The card with the link code turns into the
  "linked" answer by itself (`linkcard.go`: the last press is kept in memory for 15 minutes; **Check again** does it after a restart).
- **Connection help** has its own button on the panel; every system's steps end with going online in the game, then **Link my game**.
- **I have an error code** on Connection help opens a form (`errorcodes.go`), for players who can't type a command there or only have a photo.
- **Ranked or Casual** answers on its own card (`ux:p:mode:ranked`, `ux:p:mode:casual`); the settings card keeps its own buttons.
- **My matches** shows what waits, then the last matches; numbers of the last 24 hours link to their post.
- A battle ping has **Challenge**, an accepted challenge **Friend codes**, and a refused pick keeps the menu.
- `/leaderboard` says why the reader isn't on it (`boardWhy`); a hidden or banned player gets no reason, as others can read it.
- **Delete my data** deletes the public link post (`link_requests.post`). For links from before this version the answer still says to ask a mod.
- `/help error` answers privately. `/code` and **My friend code** have a line for the US game and one for the Japanese game (`bothCodes`), only while
  battles between the versions are on. Your own `/profile` has **Ranked or Casual** while the modes are on.
- A season ends with one post: the top 10 with level, XP and best moment (`SeasonEndText`, `BestMoments`). It pings nobody.

## Batch 199: several mod roles
- Config: `mod_role` as before, and `mod_roles` (a list) for more. `/admin mod-role` shows them; `add:` and `remove:` change them. Once changed there, the whole
  list is in `guild_settings.mod_roles` and wins over the file; `mod_role` keeps the first one for an older version.

## Batch 202: Japanese
- The bot writes English. A private answer to a player who reads Japanese is translated line by line on its way to Discord (`say`, `sayEdit`, `sayData` in
  `lang.go`) from the one table in `ja.go`, which has the English next to the Japanese. A line that isn't in the table keeps the whole answer English.
- Who: Discord's language is Japanese, or the button **日本語** on the panel (**English** takes it back). Table `member_lang` (`chosen` = the button;
  otherwise the bot only saw that the player's Discord is Japanese). Delete my data removes it, a moved account takes it along.
- The button also gives the role **日本語** in every server (`ja_role:<guild>` in meta; made for the first player, renamable, given again by the hourly sync).
- Posts for everybody stay English; match posts, contests, challenges and `/code` get one small Japanese line when one of their players reads Japanese (`jaPostLines`).
- New or reworded English text: change it in `ja.go` too. `TestJapaneseIsNotOutdated` and `TestJapaneseScreens` name what is missing.
- Not translated: tournaments, `/profile`, `/settings`, My matches, leaderboards, `/vivo`, levels, everything for mods.
- Off: `"japanese_off": true` in ffcbot.json, then SIGHUP. The button goes with the panel's next edit, the command descriptions with the reload.
- For the checker: `FFCBOT_JA_REVIEW=<file>` with `TestJapaneseReview` writes every text as JSON.
