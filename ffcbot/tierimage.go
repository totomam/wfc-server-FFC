package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The tier-list image (batch 23, owner: "the tier list image which should print when people use /tierlist";
// "Mods of the server will supply the image").
//   - /mod tier-image image:<attachment> (mods of any approved server, CanModerate): a PNG, JPEG, WEBP or GIF of at
//     most 8 MB. The bot downloads it from Discord's CDN (only https://cdn.discordapp.com and media.discordapp.net),
//     checks the bytes are one of those formats, and keeps the bytes in the bot database (tier_list_image: only the
//     latest, with the uploader and time), so /tierlist still works after the upload is deleted.
//   - /mod tier-image remove:True deletes it; /tierlist then answers privately that there is no image yet.
//   - Each change goes to every server's mod log, without pings.
//   - /tierlist (no vivosaur) with an image: a public embed with the image as a file attachment
//     (image: attachment://tierlist.<ext>), the one-line caption and the credit.
// Attachments come with the slash command's resolved data: no intent is needed.

const (
	tierImageMax     = 8 << 20 // 8 MB
	tierImageCaption = "Community tier list · `/vivo` for one vivosaur"
	tierImageTimeout = 20 * time.Second
)

// tierImageTypes: the accepted formats (sniffed from the bytes) -> file extension.
var tierImageTypes = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/gif": "gif"}

var tierImageSubcommand = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "tier-image",
	Description: "Upload the tier-list picture /tierlist shows (PNG, JPEG, WEBP, GIF, 8 MB)",
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionAttachment, Name: "image", Description: "The tier-list picture"},
		{Type: discordgo.ApplicationCommandOptionBoolean, Name: "remove", Description: "True: remove the picture"},
	}}

// tierImageName: the file name of a stored image ("tierlist.png").
func tierImageName(contentType string) string {
	ext, ok := tierImageTypes[contentType]
	if !ok {
		ext = "png"
	}
	return "tierlist." + ext
}

// TierImageEmbed: the /tierlist answer around the image file.
func TierImageEmbed(contentType string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{Title: tierListTitle, Description: tierImageCaption,
		Image:  &discordgo.MessageEmbedImage{URL: "attachment://" + tierImageName(contentType)},
		Footer: &discordgo.MessageEmbedFooter{Text: tierCredit}}
}

// sizeText: "1.2 MB" / "350 KB".
func sizeText(n int) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}

// discordCDN: the attachment URL is on Discord's CDN (https only).
func discordCDN(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "cdn.discordapp.com" || h == "media.discordapp.net"
}

// CheckTierImageAttachment: why an attachment can't be the tier-list image ("" = try it). The declared type and size
// are checked before the download; the bytes are checked again after.
func CheckTierImageAttachment(a *discordgo.MessageAttachment) string {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(a.ContentType, ";")[0]))
	switch {
	case a.Size > tierImageMax:
		return fmt.Sprintf("That file is %s. The limit is 8 MB.", sizeText(a.Size))
	case ct != "" && tierImageTypes[ct] == "":
		return "That isn't a PNG, JPEG, WEBP or GIF image."
	case !discordCDN(a.URL):
		return "Couldn't read that attachment. Upload it again."
	}
	return ""
}

// fetchTierImage downloads an attachment: at most tierImageMax bytes, one of the accepted formats by its content.
// msg is the private answer when it fails.
func (b *Bot) fetchTierImage(ctx context.Context, a *discordgo.MessageAttachment) (data []byte, contentType, msg string) {
	client := b.cdn
	if client == nil {
		client = &http.Client{Timeout: tierImageTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return nil, "", "Couldn't read that attachment. Upload it again."
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("tier image download: %v", err)
		return nil, "", "Couldn't download that image from Discord. Try again."
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("tier image download: HTTP %d", resp.StatusCode)
		return nil, "", "Couldn't download that image from Discord. Try again."
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, tierImageMax+1))
	if err != nil {
		log.Printf("tier image download: %v", err)
		return nil, "", "Couldn't download that image from Discord. Try again."
	}
	if len(data) > tierImageMax {
		return nil, "", "That file is over 8 MB. The limit is 8 MB."
	}
	contentType = http.DetectContentType(data)
	if tierImageTypes[contentType] == "" || len(data) == 0 {
		return nil, "", "That isn't a PNG, JPEG, WEBP or GIF image."
	}
	return stripImageMeta(data, contentType), contentType, ""
}

// cmdTierImage: /mod tier-image image:<attachment> | remove:True (mods of any approved server).
func (b *Bot) cmdTierImage(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData,
	opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	if b.store == nil {
		b.replyEphemeral(i, "Couldn't save that. Try again.")
		return
	}
	var att *discordgo.MessageAttachment
	remove := false
	for _, o := range opts {
		switch {
		case o.Name == "image" && o.Type == discordgo.ApplicationCommandOptionAttachment:
			if id, ok := o.Value.(string); ok && d.Resolved != nil {
				att = d.Resolved.Attachments[id]
			}
		case o.Name == "remove" && o.Type == discordgo.ApplicationCommandOptionBoolean:
			remove, _ = o.Value.(bool)
		}
	}
	mod := i.Member.User.ID
	switch {
	case att != nil && remove:
		b.replyEphemeral(i, "Choose one: an image, or `remove:True`.")
		return
	case remove:
		b.defer_(i, true) // batch 168
		ctx, cancel := b.ctx()
		defer cancel()
		ok, err := b.store.ClearTierImage(ctx)
		switch {
		case err != nil:
			log.Printf("tier image remove: %v", err)
			b.editReply(i, "Couldn't save that. Try again.")
		case !ok:
			b.editReply(i, "There is no tier-list image.")
		default:
			b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTierImage}, fmt.Sprintf("%s removed the tier-list image (in %s).", mention(mod), b.serverLabel(g.GuildID)))
			b.editReply(i, "Removed the tier-list image. `/tierlist` has no picture until a mod sets one.")
		}
		return
	case att == nil:
		b.replyEphemeral(i, "Attach the tier-list image (PNG, JPEG, WEBP or GIF, up to 8 MB), or use `remove:True`.")
		return
	}
	if why := CheckTierImageAttachment(att); why != "" {
		b.replyEphemeral(i, why)
		return
	}
	b.defer_(i, true) // the download can take longer than Discord's 3 s
	ctx, cancel := context.WithTimeout(context.Background(), tierImageTimeout+10*time.Second)
	defer cancel()
	data, ct, msg := b.fetchTierImage(ctx, att)
	if msg != "" {
		b.editReply(i, msg)
		return
	}
	if err := b.store.SetTierImage(ctx, TierImage{ContentType: ct, Data: data, UploadedBy: mod, UploadedAt: b.now()}); err != nil {
		log.Printf("tier image save: %v", err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	kind := strings.ToUpper(tierImageTypes[ct])
	b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTierImage}, fmt.Sprintf("%s set the tier-list image (%s, %s) (in %s). `/tierlist` shows it.", mention(mod), kind, sizeText(len(data)),
		b.serverLabel(g.GuildID)))
	b.editReply(i, fmt.Sprintf("Saved the tier-list image (%s, %s). `/tierlist` shows it; `/mod tier-image remove:True` takes it off.",
		kind, sizeText(len(data))))
}

// Batch 36 (red team 2026-12-14): /tierlist used to read the whole image (up to 8 MB) from the database and upload
// it again on every call (~26 MB each; a few at once went past the bot's MemoryMax=64M). Now the image is uploaded
// once: the CDN URL of the first successful post's attachment is kept in meta (metaTierImageURL, with the stored
// image's version and the URL's expiry) and later answers embed that URL, without a file. A new image (another
// version), an URL about to expire, or an answer with the URL that fails, uploads the file again. One upload at a
// time (tierUploadSem): the others wait for it and then use its URL.
const (
	metaTierImageURL = "tier_image_url" // "<version>|<url>"
	tierURLMargin    = 2 * time.Hour    // re-upload when the URL expires within this
	tierUploadWait   = 30 * time.Second // how long an answer waits for another upload in flight
)

// tierUploadSem: one tier-image upload in flight at a time.
var tierUploadSem = make(chan struct{}, 1)

// tierImageVersion: the version of a stored image (its upload time).
func tierImageVersion(img TierImage) string { return strconv.FormatInt(img.UploadedAt.UnixMicro(), 10) }

// TierURLUsable: the stored "<version>|<url>" is for version and its URL is a Discord CDN URL that doesn't expire
// within tierURLMargin of now ("ex" is the hex expiry Discord signs attachment URLs with; none = no expiry known).
func TierURLUsable(stored, version string, now time.Time) (string, bool) {
	v, u, ok := strings.Cut(stored, "|")
	if !ok || v != version || !discordCDN(u) {
		return "", false
	}
	if p, err := url.Parse(u); err == nil {
		if ex := p.Query().Get("ex"); ex != "" {
			sec, err := strconv.ParseInt(ex, 16, 64)
			if err != nil || time.Unix(sec, 0).Before(now.Add(tierURLMargin)) {
				return "", false
			}
		}
	}
	return u, true
}

// cachedTierURL: the usable CDN URL of the current image, "" when there is none.
func (b *Bot) cachedTierURL(ctx context.Context, version string) string {
	stored, err := b.store.Meta(ctx, metaTierImageURL)
	if err != nil {
		return ""
	}
	u, _ := TierURLUsable(stored, version, b.now())
	return u
}

// postTierImage: the public /tierlist answer with the stored image (deferred: the upload can take a moment). If the
// image is gone or unreadable after the check, the deferred answer is replaced by a private line.
func (b *Bot) postTierImage(i *discordgo.InteractionCreate) {
	b.defer_(i, false)
	ctx, cancel := context.WithTimeout(context.Background(), tierUploadWait+30*time.Second)
	defer cancel()
	info, ok, err := b.store.TierImageInfo(ctx)
	switch {
	case err != nil:
		log.Printf("tier list image: %v", err)
		b.replyPrivateAfterPublicDefer(i, "Couldn't read the tier list. Try again in a minute.")
		return
	case !ok:
		b.replyPrivateAfterPublicDefer(i, tierNoImage)
		return
	}
	version := tierImageVersion(info)
	if u := b.cachedTierURL(ctx, version); u != "" && b.tierURLAlive(ctx, u) && b.postTierURL(i, u) {
		return
	}
	// Upload (one at a time); whoever waited uses the URL the upload before them left.
	select {
	case tierUploadSem <- struct{}{}:
	case <-time.After(tierUploadWait):
		b.replyPrivateAfterPublicDefer(i, "The tier list is busy. Try again in a minute.")
		return
	}
	defer func() { <-tierUploadSem }()
	if u := b.cachedTierURL(ctx, version); u != "" && b.postTierURL(i, u) {
		return
	}
	img, ok, err := b.store.TierImageNow(ctx)
	switch {
	case err != nil:
		log.Printf("tier list image: %v", err)
		b.replyPrivateAfterPublicDefer(i, "Couldn't read the tier list. Try again in a minute.")
		return
	case !ok:
		b.replyPrivateAfterPublicDefer(i, tierNoImage)
		return
	}
	embeds := []*discordgo.MessageEmbed{TierImageEmbed(img.ContentType)}
	msg, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Embeds: &embeds, AllowedMentions: noMentions(),
		Files: []*discordgo.File{{Name: tierImageName(img.ContentType), ContentType: img.ContentType, Reader: bytes.NewReader(img.Data)}}})
	img.Data = nil
	if err != nil {
		log.Printf("tier list image post: %v", err)
		// Batch 52 (bot audit R4): the public "thinking" answer was left for ever.
		b.replyPrivateAfterPublicDefer(i, "Couldn't post the tier list. Try again in a minute.")
		return
	}
	if msg != nil && len(msg.Attachments) > 0 && msg.Attachments[0] != nil && discordCDN(msg.Attachments[0].URL) {
		if err := b.store.SetMeta(ctx, metaTierImageURL, tierImageVersion(img)+"|"+msg.Attachments[0].URL); err != nil {
			log.Printf("tier list image url: %v", err)
		}
	}
}

// tierURLAlive (batch 52, bot audit R3): whether the cached image URL still works. Discord removes an attachment
// with its message, but an embed with its URL is still accepted, so a deleted /tierlist answer left every later one
// with a broken image. A HEAD request (at most once per tierURLCheckEvery for the same URL) tells; a 404 or 403
// drops the URL so the image is uploaded again. When the check itself fails, the URL is used.
func (b *Bot) tierURLAlive(ctx context.Context, u string) bool {
	tierURLChecked.Lock()
	fresh := tierURLChecked.url == u && time.Since(tierURLChecked.at) < tierURLCheckEvery
	tierURLChecked.Unlock()
	if fresh {
		return true
	}
	client := &http.Client{Timeout: 3 * time.Second}
	if b.s != nil && b.s.Client != nil {
		client = b.s.Client
	}
	hctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodHead, u, nil)
	if err != nil {
		return true
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("tier list image check: %v", err)
		return true
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden {
		log.Printf("tier list image URL is gone (%d): uploading it again", resp.StatusCode)
		if err := b.store.SetMeta(ctx, metaTierImageURL, ""); err != nil {
			log.Printf("tier list image url: %v", err)
		}
		return false
	}
	tierURLChecked.Lock()
	tierURLChecked.url, tierURLChecked.at = u, time.Now()
	tierURLChecked.Unlock()
	return true
}

// tierURLChecked: the image URL last seen working, and when (batch 52, bot audit R3).
var tierURLChecked struct {
	sync.Mutex
	url string
	at  time.Time
}

// tierURLCheckEvery: how long a URL seen working isn't checked again (batch 52, bot audit R3).
const tierURLCheckEvery = 10 * time.Minute

// postTierURL: the /tierlist answer with the image by its CDN URL (no file). false = it failed (the stored URL is
// dropped, the caller uploads again).
func (b *Bot) postTierURL(i *discordgo.InteractionCreate, u string) bool {
	e := TierImageEmbed("")
	e.Image = &discordgo.MessageEmbedImage{URL: u}
	embeds := []*discordgo.MessageEmbed{e}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Embeds: &embeds, AllowedMentions: noMentions()}); err != nil {
		log.Printf("tier list image by url: %v (uploading it again)", err)
		ctx, cancel := b.ctx()
		defer cancel()
		_ = b.store.SetMeta(ctx, metaTierImageURL, "")
		return false
	}
	return true
}
