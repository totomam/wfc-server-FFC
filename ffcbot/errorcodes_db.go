package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Error codes editable by mods (batch 17b, owner). The /error table lives in the bot database (table error_codes),
// seeded from the Go table (errorcodes.go ErrorTable) with INSERT ... ON CONFLICT DO NOTHING at every start: rows
// already there are left alone, rows added to the Go table later are added. Then UpdateErrorTexts brings the rows no mod
// edited to the Go table's text, so a changed text needs no code of its own. /error and the
// "Explain FFC error" menu read the database copy (cached for errorCacheFor); while the database doesn't answer, or
// holds no rows, they use the Go table.
//   - /mod bot error-edit code:<n> (mods of any approved server, batch 21): a form with the title and the steps of the row /error shows for
//     that code (a range row changes for the whole range); a code no row covers gets a new single-code row. The
//     restore page stays the placeholder {restore_url}. Saved with the editor and time; every mod log gets a line.
//   - /mod bot error-list (mods of any approved server, batch 21): every row, privately, with who edited it.
// The DNS flag and the source note are not editable (developers keep them in the Go table).

const (
	errorCacheFor   = 5 * time.Minute
	errModalPrefix  = "errmod:"
	errTitleMax     = 100
	errStepsMax     = 1500
	errFieldTitle   = "title"
	errFieldSteps   = "steps"
	errEditedSrcNew = "added by a mod"
)

var errorSubcommands17b = []*discordgo.ApplicationCommandOption{
	{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "error-edit", Description: "Edit the /help error text of an error code",
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionInteger, Name: "code", Description: "The error code, e.g. 86420", Required: true,
				MinValue: ptrF(1), MaxValue: 999999},
		}},
	{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "error-list", Description: "The /help error table and who edited it"},
}

// ErrorRow is an error_codes row.
type ErrorRow struct {
	ErrorEntry
	EditedBy string
	EditedAt time.Time
}

// errorTable: the table /error uses: the database copy, else the Go table.
func (b *Bot) errorTable() []ErrorEntry {
	if b.store == nil {
		return ErrorTable
	}
	st := &b.b17
	st.mu.Lock()
	if st.errTable != nil && b.now().Sub(st.errAt) < errorCacheFor {
		t := st.errTable
		st.mu.Unlock()
		return t
	}
	st.mu.Unlock()
	rows, err := b.loadErrorRows()
	if err != nil || len(rows) == 0 {
		if err != nil {
			log.Printf("error table: %v (using the built-in one)", err)
		}
		return ErrorTable
	}
	t := make([]ErrorEntry, len(rows))
	for k, r := range rows {
		t[k] = r.ErrorEntry
	}
	st.mu.Lock()
	st.errTable, st.errAt = t, b.now()
	st.mu.Unlock()
	return t
}

// loadErrorRows seeds the database copy once per process, then reads it.
func (b *Bot) loadErrorRows() ([]ErrorRow, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second) // /error answers within Discord's 3 s
	defer cancel()
	st := &b.b17
	st.mu.Lock()
	seeded := st.errSeeded
	st.mu.Unlock()
	if !seeded {
		if err := b.store.SeedErrorCodes(ctx, ErrorTable); err != nil {
			return nil, err
		}
		if n, err := b.store.UpdateErrorTexts(ctx, ErrorTable); err != nil {
			return nil, err
		} else if n > 0 {
			log.Printf("error table: %d unedited row(s) moved to the current text", n)
		}
		st.mu.Lock()
		st.errSeeded = true
		st.mu.Unlock()
	}
	return b.store.ErrorRows(ctx)
}

// UpdateErrorTexts gives every row that no mod edited the title, text, DNS flag and source of table. n = rows changed.
func (s *Store) UpdateErrorTexts(ctx context.Context, table []ErrorEntry) (n int, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, e := range table {
		tag, err := tx.Exec(ctx, `UPDATE error_codes SET title = $3, fix = $4, dns = $5, src = $6
			WHERE from_code = $1 AND to_code = $2 AND edited_by = '' AND (title, fix, dns, src) IS DISTINCT FROM ($3, $4, $5::boolean, $6)`,
			e.From, e.To, e.Title, e.Fix, e.DNS, e.Src)
		if err != nil {
			return 0, err
		}
		n += int(tag.RowsAffected())
	}
	return n, tx.Commit(ctx)
}

// errorCodesTick: the seed at start (tick runs at once), so the table is in the database before anyone edits it.
func (b *Bot) errorCodesTick() {
	b.b17.mu.Lock()
	seeded := b.b17.errSeeded
	b.b17.mu.Unlock()
	if !seeded {
		_ = b.errorTable()
	}
}

// forgetErrorCache: the next /error reads the database again.
func (b *Bot) forgetErrorCache() {
	b.b17.mu.Lock()
	b.b17.errTable = nil
	b.b17.mu.Unlock()
}

// onErrorCommand: /mod bot error-edit and /mod bot error-list (batch 54; were /admin).
func (b *Bot) onErrorCommand(i *discordgo.InteractionCreate, g *GuildConfig, sub string, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !b.requireBotMod(i, g) { // batch 54: every mod (was /admin, admin43.go)
		return
	}
	if sub == "error-list" {
		rows, err := b.loadErrorRows()
		if err != nil {
			b.replyEphemeral(i, "Couldn't read the error table. Try again.")
			return
		}
		b.replyEphemeral(i, ErrorListText(rows))
		return
	}
	n := int(optInt(opts, "code"))
	rows, err := b.loadErrorRows()
	if err != nil {
		b.replyEphemeral(i, "Couldn't read the error table. Try again.")
		return
	}
	row, found := ErrorRowFor(rows, n)
	if !found {
		row = ErrorRow{ErrorEntry: ErrorEntry{From: n, To: n, Src: errEditedSrcNew}}
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal,
		Data: ErrorModal(row)}); err != nil {
		log.Printf("error form: %v", err)
	}
}

// ErrorRowFor: the row /error shows for code n (the narrowest range containing it).
func ErrorRowFor(rows []ErrorRow, n int) (ErrorRow, bool) {
	best := -1
	for k, r := range rows {
		if n < r.From || n > r.To {
			continue
		}
		if best < 0 || r.To-r.From < rows[best].To-rows[best].From {
			best = k
		}
	}
	if best < 0 {
		return ErrorRow{}, false
	}
	return rows[best], true
}

// rangeText: "86420" or "86000–86999".
func rangeText(from, to int) string {
	if from == to {
		return strconv.Itoa(from)
	}
	return fmt.Sprintf("%d–%d", from, to)
}

// ErrorModal: the edit form of a row (custom id errmod:<from>:<to>).
func ErrorModal(r ErrorRow) *discordgo.InteractionResponseData {
	title := "Error " + rangeText(r.From, r.To)
	if r.From != r.To {
		title += " (whole range)"
	}
	return &discordgo.InteractionResponseData{CustomID: fmt.Sprintf("%s%d:%d", errModalPrefix, r.From, r.To), Title: truncRunes(title, 45),
		Components: []discordgo.MessageComponent{
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{CustomID: errFieldTitle, Label: "Title",
				Style: discordgo.TextInputShort, Value: r.Title, Required: true, MaxLength: errTitleMax}}},
			discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{CustomID: errFieldSteps,
				Label: "Steps (keep {restore_url}, {owner_contact})", Style: discordgo.TextInputParagraph, Value: truncRunes(r.Fix, errStepsMax),
				Required: true, MaxLength: errStepsMax}}},
		}}
}

// onErrorModal: the edit form came back.
func (b *Bot) onErrorModal(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ModalSubmitInteractionData) {
	if !b.requireBotMod(i, g) { // batch 54: every mod (was /admin, admin43.go)
		return
	}
	parts := strings.Split(strings.TrimPrefix(d.CustomID, errModalPrefix), ":")
	if len(parts) != 2 {
		return
	}
	from, err1 := strconv.Atoi(parts[0])
	to, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || from < 1 || to < from {
		return
	}
	v := ModalValues(d.Components)
	title, steps := strings.TrimSpace(v[errFieldTitle]), strings.TrimSpace(v[errFieldSteps])
	if title == "" || steps == "" || len([]rune(title)) > errTitleMax || len([]rune(steps)) > errStepsMax {
		b.replyEphemeral(i, "The title and the steps can't be empty (title up to 100 characters, steps up to 1500).")
		return
	}
	b.defer_(i, true) // batch 168
	ctx, cancel := b.ctx()
	defer cancel()
	if err := b.store.SaveErrorRow(ctx, from, to, title, steps, i.Member.User.ID, b.now()); err != nil {
		log.Printf("error edit: %v", err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	b.forgetErrorCache()
	log.Printf("mod %s edited error %s", i.Member.User.ID, rangeText(from, to))
	b.modAct(ctx, true, ModAction{Mod: i.Member.User.ID, Guild: g.GuildID, Kind: ActErrorEdit, Target: rangeText(from, to)}, fmt.Sprintf("%s edited the /help error text of %s: %s", mention(i.Member.User.ID), rangeText(from, to), escapeName(title))) // batch 54: a mod action
	cfg := b.cfg()
	b.editReply(i, truncRunes("Saved. /help error now says:\n\n"+ErrorTextFor(cfg, b.errorTable(), strconv.Itoa(from)), 1990))
}

// ErrorListText: /mod bot error-list.
func ErrorListText(rows []ErrorRow) string {
	var lines []string
	for _, r := range rows {
		l := "`" + rangeText(r.From, r.To) + "` " + escapeName(r.Title)
		if r.EditedBy != "" {
			l += " · edited by " + mention(r.EditedBy) + " " + ts(r.EditedAt, "d")
		}
		lines = append(lines, l)
	}
	if len(lines) == 0 {
		return "The error table is empty (the built-in one is in use)."
	}
	return truncRunes("**/help error table** (`/mod bot error-edit code:<n>` to change one)\n"+strings.Join(lines, "\n"), 1990)
}
