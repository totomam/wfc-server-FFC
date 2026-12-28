package api

import (
	"net/http"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffcbonus"
	"wwfc/ffccollect"
	"wwfc/ffcstats"
	"wwfc/gpcm"
)

var (
	db database.Connection

	apiSecret string

	// selfRestoreEnabled is the kill switch for the public self-service friend-code restore (audit 2026-11-30):
	// false (the default, absent config.xml <selfRestoreEnabled>) makes both its page and its endpoint 404.
	selfRestoreEnabled bool
)

// registeredEventTypes is what StartServer passes to db.RegisterEvents - a package var, not an inline literal,
// so a test can assert a given type is actually registered without needing a live database connection. A
// logging.Event call for a type missing from this list is silently dropped: it never reaches the events table.
var registeredEventTypes = []string{
	"profile_kicked",
	"profile_banned",
	"profile_unbanned",
	// Self-service friend-code restore (audit 2026-11-30, ffc_restore_fc.go): these two were missing here, so
	// every such event was silently dropped rather than stored.
	"ffc_self_restore",
	"ffc_self_restore_undo",
	// Code audit of release 2dcfbc3, tier 3 item 8: error 60000 observability. ffc_profile_id_mismatch
	// (gpcm/login.go) and ffc_new_profile_name_collision (database/login.go) flag the two real-world login
	// outcomes that usually mean a player's save remembers an ID this server doesn't recognize, previously
	// visible only as a generic "DB error"/"Created new GPCM user" log line. ffc_self_restore_rejected
	// (ffc_restore_fc.go) is every self-service restore rejection, not just successes, so rejection reasons are
	// visible and countable without having to read the raw ffc_restore_requests table.
	"ffc_profile_id_mismatch",
	"ffc_new_profile_name_collision",
	"ffc_self_restore_rejected",
	// Batch 12 (audit item A, ffc_restore_fc.go): an ambiguous attempt kept for mod review, and a review's outcome.
	"ffc_self_restore_review",
	"ffc_restore_review_closed",
	// Batch 37: local PvE (sake/ffc_pve.go): a CPU battle started, and its result (pve_result was webhook-only).
	"pve_started",
	"pve_result",
	// Batch 37: every completed or refused Discord link (ffcplay), for mods auditing /link (red team B3).
	"ffc_discord_link",
	// Batch 134: three that were raised but never stored.
	"ban_address_match",
	"ffc_login_no_status",
	"ffc_login_profile_id_ignored",
}

func StartServer(reload bool) {
	// Get config
	config := common.GetConfig()

	apiSecret = config.APISecret
	selfRestoreEnabled = config.SelfRestoreEnabled != nil && *config.SelfRestoreEnabled
	ownerContactName = config.OwnerContactName // batch 28: the restore page's contact (ffc_restore_fc_page.go)
	ffcPatchUS.dir = config.FFCPatchDir
	adminLoopbackOnly = config.AdminLoopbackOnly
	sourceRepoURL = config.SourceURL
	ffcTableCatalogDir = config.BalanceEditor.CatalogDir
	if config.PersonalDataRetentionDays != nil {
		privacyRetentionDays = *config.PersonalDataRetentionDays // privacy policy (ffc_privacy_page.go)
	}
	privacyEmail = config.PrivacyEmail
	privacyCountryTotals = config.FFCStats.Enabled && config.FFCStats.CountryDB != ""

	// Start SQL
	db = database.Start(config)

	// FFC Discord bot API (ffc_bot.go): only with <discordBot><enabled> and a key file.
	if config.DiscordBot.Enabled {
		botAPIKey = loadBotAPIKey(config.DiscordBot.APIKeyPath)
		botDB = &db
		ownerCheckDB = &db // batch 14 (ffc_bot_owner_check.go)
	}
	ffcbonus.NewsSource = ffcNews   // #76 in-game news (ffc_news.go)
	ffcbonus.BadgeSource = ffcBadge // #78 Plaza ghost badges (ffc_badge.go)
	ffcstats.Names = ffcLbNames     // #52 leaderboard names (ffc_lbnames.go)
	// Batch 37 (C2b): the self-service restore picks the one candidate save that is online (gpcm session).
	database.ProfileOnline = gpcm.IsLoggedIn
	// Batch 37: the dashboard stores these counters every 15 minutes (ffc_online_samples; only with <ffcStats>).
	ffccollect.SetOnlineCounts(func() ffccollect.OnlineCounts {
		c, _ := ffcOnlineNow()
		return ffccollect.OnlineCounts{Online: c.Online, Matchmaking: c.Matchmaking, InBattle: c.InBattle, Modded: c.Modded, Vanilla: c.Vanilla}
	})

	db.RegisterEvents(config, registeredEventTypes)
	startVideos() // batch 178 (ffc_video.go)
}

func Shutdown() {
	stopVideos()
	db.Close()
}

func RegisterHandlers(mux *http.ServeMux) {
	// FFC-DECOMP AUD-05 SEC-135: the public upstream read routes share the FFC per-IP limit
	mux.HandleFunc("/api/groups", ffcLimited(loopbackOnly(HandleGroups))) // owner: room list (names, pids, friend codes) is not public
	mux.HandleFunc("/api/stats", ffcLimited(HandleStats))
	mux.HandleFunc("/api/ban", adminGuard(HandleBan))
	mux.HandleFunc("/api/unban", adminGuard(HandleUnban))
	mux.HandleFunc("/api/kick", adminGuard(HandleKick))
	mux.HandleFunc("/api/baninfo", ffcLimited(HandleBanInfo))
	mux.HandleFunc("/api/ffc/leaderboard", ffcLimited(HandleFFCLeaderboard))
	mux.HandleFunc("/api/ffc/vivosaurs", ffcLimited(HandleFFCVivosaurs))
	mux.HandleFunc("/api/ffc/h2h", ffcLimited(HandleFFCH2H))
	mux.HandleFunc("/api/ffc/matches", ffcLimited(HandleFFCMatches))
	mux.HandleFunc("/api/ffc/seasons", ffcLimited(HandleFFCSeasons))
	mux.HandleFunc("/api/ffc/teams", ffcLimited(HandleFFCTeams))
	mux.HandleFunc("/api/ffc/balance", ffcLimited(HandleFFCBalance))
	mux.HandleFunc("/api/ffc/tournaments", ffcLimited(HandleFFCTournaments))
	mux.HandleFunc("/api/ffc/rewards", ffcLimited(HandleFFCRewards))
	mux.HandleFunc("/api/ffc/challenges", ffcLimited(HandleFFCChallenges))
	mux.HandleFunc("/api/ffc/admin/flagged", adminGuard(HandleFFCFlagged))
	mux.HandleFunc("/api/ffc/admin/matches", adminGuard(HandleFFCAdminMatches))
	mux.HandleFunc("/api/ffc/admin/restore_fc", adminGuard(HandleFFCRestoreFC)) // ffc-decomp s144: give an old save its old friend code back
	mux.HandleFunc("/api/ffc/restore_fc", HandleFFCSelfRestoreFC)               // self-service version: has its own rate limits, not ffcLimited
	mux.HandleFunc("/api/ffc/admin/restore_fc/undo", adminGuard(HandleFFCRestoreFCUndo))
	mux.HandleFunc("/api/ffc/admin/restore_fc/requests", adminGuard(HandleFFCRestoreFCRequests))
	mux.HandleFunc("/api/ffc/admin/restore_fc/rejections", adminGuard(HandleFFCRestoreFCRejections)) // audit 2026-11-30 item 8: counts by reason
	mux.HandleFunc("/api/ffc/admin/restore_fc/reviews", adminGuard(HandleFFCRestoreFCReviews))       // batch 12: ambiguous attempts pending mod review
	mux.HandleFunc("/api/ffc/admin/restore_fc/review", adminGuard(HandleFFCRestoreFCReview))         // batch 12: resolve or dismiss one
	mux.HandleFunc("/ffc/restore_fc", HandleFFCRestoreFCPage)
	mux.HandleFunc("/ffc/patch", HandleFFCPatchPage)  // player patch page (unlisted, no login; ffc_patch.go)
	mux.HandleFunc("/ffc/patch/", HandleFFCPatchFile) // the patch file itself
	mux.HandleFunc("/api/ffc/online", ffcLimited(HandleFFCOnline))
	mux.HandleFunc("/api/ffc/admin/dashboard", adminGuard(HandleFFCDashboard))
	mux.HandleFunc("/api/ffc/admin/bonus", adminGuard(HandleFFCBonus))
	mux.HandleFunc("/api/ffc/admin/mail", adminGuard(HandleFFCMail))
	mux.HandleFunc("/api/ffc/admin/motd", adminGuard(HandleFFCMotd))
	mux.HandleFunc("/api/ffc/admin/boot", adminGuard(HandleFFCBoot))
	mux.HandleFunc("/api/ffc/admin/table", adminGuard(HandleFFCTable))
	mux.HandleFunc("/api/ffc/admin/events", adminGuard(HandleFFCEvents))
	mux.HandleFunc("/api/ffc/plaza", ffcLimited(HandleFFCPlaza))
	mux.HandleFunc("/api/ffc/admin/ratings", adminGuard(HandleFFCRatings))
	mux.HandleFunc("/api/ffc/admin/links", adminGuard(HandleFFCLinks))
	mux.HandleFunc("/api/ffc/admin/names", adminGuard(HandleFFCNames))
	mux.HandleFunc("/api/ffc/admin/banned", adminGuard(HandleFFCBanned))
	mux.HandleFunc("/api/ffc/banned", ffcLimited(HandleFFCBannedPublic))
	mux.HandleFunc("/ffc/widget", HandleFFCWidget)

	// Ops batch 2026-12-05 (research items P1, P2, P4, A4, A6-A8).
	mux.HandleFunc("/api/ffc/health", ffcLimited(HandleFFCHealth)) // monitor: up, DB, online counts, commit
	mux.HandleFunc("/ffc/errors", HandleFFCErrorsPage)             // error-code lookup
	mux.HandleFunc("/ffc/bans", HandleFFCBansPage)                 // ban lookup (uses /api/baninfo)
	mux.HandleFunc("/ffc/crossplay", HandleFFCCrossplayPage)       // US-Japan play, English and Japanese
	mux.HandleFunc("/ffc/jp", HandleFFCJapanRedirect)
	mux.HandleFunc("/api/ffc/crosscode", ffcLimited(HandleFFCCrossCode)) // friend code for the other version
	mux.HandleFunc("/ffc/play", HandleFFCPlayPage)                       // batch 173: play in the browser (off by default)
	mux.HandleFunc("/api/ffc/play", HandleFFCPlay)                       // has its own limits, not ffcLimited
	mux.HandleFunc(videoPagePath, HandleFFCVideo)                        // batch 178: replay videos (off by default)
	mux.HandleFunc(VideoUploadPath, HandleFFCVideoUpload)                // signed requests, its own limit
	mux.HandleFunc("/api/ffc/admin/videos", loopbackOnly(HandleFFCAdminVideos))
	mux.HandleFunc("/ffc/privacy", HandleFFCPrivacyPage)                  // privacy notice
	mux.HandleFunc("/api/ffc/admin/alts", adminGuard(HandleFFCAlts))      // shared console / IP groups
	mux.HandleFunc("/api/ffc/admin/bans", adminGuard(HandleFFCAdminBans)) // active bans
	mux.HandleFunc("/api/ffc/admin/lockdown", adminGuard(HandleFFCLockdown))
	mux.HandleFunc("/api/ffc/admin/ui", adminGuard(HandleFFCAdminUI))                  // read-only admin page
	mux.HandleFunc("/api/ffc/admin/stats_daily", adminGuard(HandleFFCAdminStatsDaily)) // dashboard stats (ffc_stats_daily.go)

	// FFC Discord bot (ffc_bot.go): loopback + bot key only.
	mux.HandleFunc("/api/ffc/bot/link/start", botGuard(HandleFFCBotLinkStart))
	mux.HandleFunc("/api/ffc/bot/link/status", botGuard(HandleFFCBotLinkStatus))
	mux.HandleFunc("/api/ffc/bot/unlink", botGuard(HandleFFCBotUnlink))
	mux.HandleFunc("/api/ffc/bot/profiles", botGuard(HandleFFCBotProfiles))
	mux.HandleFunc("/api/ffc/bot/battles", botGuard(HandleFFCBotBattles))
	mux.HandleFunc("/api/ffc/bot/playtime", botGuard(HandleFFCBotPlaytime))
	mux.HandleFunc("/api/ffc/bot/banned", botGuard(HandleFFCBotBanned))
	mux.HandleFunc("/api/ffc/bot/transfer", botGuard(HandleFFCBotTransfer))
	mux.HandleFunc("/api/ffc/bot/results", botGuard(HandleFFCBotResults))
	mux.HandleFunc("/api/ffc/bot/battle_results", botGuard(HandleFFCBotBattleResults))   // batch 89 (shadow results)
	mux.HandleFunc("/api/ffc/bot/restore_reviews", botGuard(HandleFFCBotRestoreReviews)) // batch 13 (ffc_bot_restore.go)
	mux.HandleFunc("/api/ffc/bot/restore_review", botGuard(HandleFFCBotRestoreReview))
	mux.HandleFunc("/api/ffc/bot/restore_review/undo", botGuard(HandleFFCBotRestoreReviewUndo))
	mux.HandleFunc("/api/ffc/bot/status", botGuard(HandleFFCBotStatus))                     // batch 14: counts for the bot's presence and status embed (ffc_bot_status.go)
	mux.HandleFunc("/api/ffc/bot/owner_check/start", botGuard(HandleFFCBotOwnerCheckStart)) // batch 14 (ffc_bot_owner_check.go)
	mux.HandleFunc("/api/ffc/bot/owner_check/status", botGuard(HandleFFCBotOwnerCheckStatus))
	mux.HandleFunc("/api/ffc/bot/owner_checks", botGuard(HandleFFCBotOwnerChecks))
	mux.HandleFunc("/api/ffc/bot/videos", botGuard(HandleFFCBotVideos)) // batch 178 (ffc_video.go)
	mux.HandleFunc("/api/ffc/bot/video", botGuard(HandleFFCBotVideo))
}
