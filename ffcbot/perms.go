package main

import "github.com/bwmarrin/discordgo"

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

// IsMod: the member has the configured mod role, or Administrator in that server.
func IsMod(g *GuildConfig, member *discordgo.Member) bool {
	if g == nil || member == nil {
		return false
	}
	if member.Permissions&discordgo.PermissionAdministrator != 0 {
		return true
	}
	for _, r := range member.Roles {
		if r == g.ModRole {
			return true
		}
	}
	return false
}
