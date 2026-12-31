package main

import (
	"strings"
	"testing"
)

// Batch 63: the feature-list card for the updates channel.
func TestBatch63FeatureList(t *testing.T) {
	e := featureListEmbed(FeatureListText)
	if !strings.HasPrefix(e.Description, "Here is everything the FFC BOT can do.") || len(e.Description) > 4096 || len(e.Title) > 256 {
		t.Fatal(len(e.Description), e.Title)
	}
	if hasEmoji(e.Title + e.Description) {
		t.Fatal("emoji")
	}
	for _, want := range []string{"**Getting started**", "**Playing**", "**Your stats**", "**Tournaments**", "**Help and info**", "**Fair play**", "**For mods**",
		"`/link`", "**My matches**", "Challenge to a battle", "`/settings`", LookupMenuName, "The bot never DMs you."} {
		if !strings.Contains(e.Description, want) {
			t.Errorf("missing %q", want)
		}
	}
	if featureListHash(FeatureListText) == "" || len(featureListHash(FeatureListText)) != 16 {
		t.Fatal(featureListHash(FeatureListText))
	}
}

// The config accepts updates_channel as a Discord id only.
func TestBatch63UpdatesChannelConfig(t *testing.T) {
	c := &Config{Guilds: []GuildConfig{{GuildID: "100000000000000101", UpdatesChannel: "not-an-id"}}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "updates_channel") {
		t.Fatal("bad updates_channel accepted")
	}
}

// The JP ROM patch is retired: the feature card must no longer mention it or the /ffc/jp page.
func TestFeatureCardNoRetiredPatch(t *testing.T) {
	d := featureListEmbed(FeatureListText).Description
	if strings.Contains(d, "/ffc/jp") || strings.Contains(d, "cross-play patch") {
		t.Fatal("feature card still mentions the retired JP cross-play patch")
	}
	if len(d) > 4096 {
		t.Fatal(len(d))
	}
}
