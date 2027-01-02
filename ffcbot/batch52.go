package main

import (
	"context"
	"errors"
	"log"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Batch 52 (bot audit UX-10): helpers for the self-updating posts (panel, live leaderboard, status embed, mod
// dashboard) whose channel was deleted.

// goneChannel: err is Discord's "Unknown Channel" (10003): the channel itself is deleted (or out of reach).
func goneChannel(err error) bool {
	var re *discordgo.RESTError
	return errors.As(err, &re) && re.Message != nil && re.Message.Code == discordgo.ErrCodeUnknownChannel
}

// forgetChannelIfGone clears the stored channel key when err says the channel is gone, so the post isn't tried
// again every minute for ever; logged once. An admin sets the channel again with /mod setup.
func (b *Bot) forgetChannelIfGone(ctx context.Context, store kv, key string, err error) {
	if store == nil || !goneChannel(err) {
		return
	}
	if serr := store.SetMeta(ctx, key, ""); serr != nil {
		log.Printf("forget deleted channel %s: %v", key, serr)
		return
	}
	b.stickyChannelsChanged()
	b.noteLost(ctx, key)
	log.Printf("%s: the channel was deleted; the bot stops posting there until it is set again with /mod setup", key)
}

// forgetGoneChannel is forgetChannelIfGone with the bot database.
func (b *Bot) forgetGoneChannel(ctx context.Context, key string, err error) {
	if b.store == nil {
		return
	}
	b.forgetChannelIfGone(ctx, b.store, key, err)
}

func init() {
	// Batch 52 (bot audit M18): /forget-me also takes the id out of the columns that name someone as a MOD (who
	// allowed a pair, who decided a restore or a match, who last ran /mod setup) and drops a leftover tournament
	// role row; they show the stand-in id instead. A transfer leaves them (they record what that mod did).
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if !forget {
			return nil
		}
		for _, q := range []string{
			`UPDATE rating_allowed_pairs SET added_by = $2 WHERE added_by = $1`,
			`UPDATE rating_same_person SET added_by = $2 WHERE added_by = $1`,
			`UPDATE restore_decisions SET mod_id = $2 WHERE mod_id = $1`,
			`UPDATE matches SET final_by = 'mod:' || $2::text WHERE final_by = 'mod:' || $1::text`,
			`UPDATE tournament_matches SET decided_by = 'mod:' || $2::text WHERE decided_by = 'mod:' || $1::text`,
			`UPDATE guild_settings SET updated_by = $2 WHERE updated_by = $1`,
		} {
			if _, err := tx.Exec(ctx, q, from, to); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM tournament_role_holders WHERE discord_id = $1`, from)
		return err
	})
}
