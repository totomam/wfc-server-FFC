package main

import (
	"slices"

	"github.com/bwmarrin/discordgo"
)

// SideOf: which player of m userID is ("a"/"b"), "" for anyone else.
func SideOf(m *Match, userID string) string {
	switch userID {
	case m.A:
		return ClaimA
	case m.B:
		return ClaimB
	}
	return ""
}

// IsMod: the member has one of the mod roles, or Administrator in that server.
func IsMod(g *GuildConfig, member *discordgo.Member) bool {
	if g == nil || member == nil {
		return false
	}
	if member.Permissions&discordgo.PermissionAdministrator != 0 {
		return true
	}
	for _, r := range member.Roles {
		if r != "" && (r == g.ModRole || slices.Contains(g.ModRoles, r)) {
			return true
		}
	}
	return false
}

// OwnMatchText: why a mod can't decide a match or set they played in (batch 16, owner).
const OwnMatchText = "You played in this match, so another mod has to decide it."

// PlayedIn: userID is one of the two players (a mod never decides their own match or set; batch 16, owner).
func PlayedIn(userID, a, b string) bool { return userID != "" && (userID == a || userID == b) }
