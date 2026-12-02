// Copyright (c) 2026 Reliant Labs

package email

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"unicode"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// ToolName is the agent tool that sends a GTM email through this package.
const ToolName = names.ToolSendGtmEmail

// deliveryHashVersion opens the delivery part of every CardHash; a change to
// its format is a new version. v2 is the first to bind RenderVersion: v1 was
// the plain-text-only send, so a card approved under it no longer applies.
// v3 (deliveryHashAliasVersion) is v2 plus the send-as alias, used only when
// there is one: a card for the primary address keeps its v2 hash, and no v2
// hash ever matches a send from an alias. v4 (deliveryHashThreadVersion) is
// v3 plus the Gmail thread a follow-up replies in, used only for a reply in
// thread: every other card keeps its v2 or v3 hash, byte for byte, and no
// v2 or v3 hash ever matches a reply.
const (
	deliveryHashVersion       = "gtm-delivery-v2"
	deliveryHashAliasVersion  = "gtm-delivery-v3"
	deliveryHashThreadVersion = "gtm-delivery-v4"
)

// CardHash is what an approval card binds: gtm.ApprovalHash(it), the email,
// then "." and the lowercase hex SHA-256 of how it is delivered, from, as
//
//	"gtm-delivery-v2", RenderVersion, from.ConnectionID, from.Address
//
// or, when the send goes out as a send-as alias (from.FromAddress),
//
//	"gtm-delivery-v3", RenderVersion, from.ConnectionID, from.Address, from.FromAddress
//
// or, when it replies in a Gmail thread (from.Thread, a follow-up),
//
//	"gtm-delivery-v4", RenderVersion, from.ConnectionID, from.Address, from.FromAddress,
//	from.Thread.ThreadID, from.Thread.InReplyTo, from.Thread.References
//
// each written as an 8-byte big-endian length followed by its bytes. It is
// 129 characters: within the service's approval-hash limit (the item part,
// 64, is all SendItemEmail is given) and the runtime's approval map, which
// stores it as a plain string.
//
// The delivery part is what the item hash cannot bind. The sender: a changed
// default connection, a reconnect to another Google account, a channel
// re-pointed to another connection, or a channel's alias set, changed or
// cleared all change it, so a card approved for one sender never sends from
// another. The thread: a card approved as a reply to one message never
// sends into another thread, nor as a reply to a newer message (a reply
// that arrived since). And the renderer: the item hash binds the
// markdown, the HTML and plain-text parts that go out are RenderBody's
// rendering of it, and RenderVersion names that rendering, so a change to
// the renderer voids the cards approved under the old one instead of
// silently changing what an approved email looks like.
func CardHash(it gtm.Item, from Account) string {
	return gtm.ApprovalHash(it) + "." + deliveryHash(from)
}

func deliveryHash(from Account) string { return deliveryHashFor(RenderVersion, from) }

func deliveryHashFor(renderVersion string, from Account) string {
	h := sha256.New()
	fields := []string{deliveryHashVersion, renderVersion, from.ConnectionID, from.Address}
	switch t := from.Thread; {
	case !t.IsZero():
		fields = []string{deliveryHashThreadVersion, renderVersion, from.ConnectionID, from.Address, from.FromAddress, t.ThreadID, t.InReplyTo, t.References}
	case from.FromAddress != "":
		fields = []string{deliveryHashAliasVersion, renderVersion, from.ConnectionID, from.Address, from.FromAddress}
	}
	for _, field := range fields {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(field)))
		h.Write(n[:])
		h.Write([]byte(field))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// splitCardHash is a CardHash's item and delivery parts.
func splitCardHash(hash string) (item, delivery string, ok bool) {
	item, delivery, ok = strings.Cut(hash, ".")
	return item, delivery, ok && item != "" && delivery != ""
}

// Card is the approval card for sending one email item: what the owner sees
// and the hash their approval binds.
type Card struct {
	// Title is the card as the approval shows it (the activation-card layout
	// the web client reads in lib/approvalCard.ts): a lead sentence, the
	// To and Subject rows, the body as its plain-text part, then the
	// technical lines.
	Title string
	// Hash is what the owner's approval binds (CardHash): the item part,
	// gtm.ApprovalHash, which SendItemEmail checks, then "." and the
	// delivery part (the renderer's version and the sender), which
	// Approver.Execute checks against the renderer it runs and the account it
	// resolves for the send. It is opaque to the tool: the runtime stores it
	// as the approved hash and hands it back to Execute unchanged.
	Hash string
	// ItemID and Revision are the item and the revision the card shows.
	ItemID   string
	Revision int32
	// Auto is the auto-send rule that covers the send (PrepareFor): no card
	// is shown. nil: the owner's approval card is needed.
	Auto *AutoCover
}

// Card layout, in step with the web client (frontends/web/src/lib/
// approvalCard.ts and internal/handlers/trigger/activation_card.go): a
// "Label: value" line under the lead is a row, and "\n\n" + cardDetailsHeading
// + "\n" starts the technical lines.
const (
	cardDetailsHeading = "Technical details"
	// bodyMarker starts every body line, so no line of the body can read as a
	// row ("To: someone@else") or, with an empty line before it, as the
	// technical-details heading.
	bodyMarker = "│"
	// leadSubjectLimit bounds the subject quoted in the lead; the Subject row
	// carries it whole.
	leadSubjectLimit = 120
)

// BuildCard lays out the approval card for it, sent from the Gmail account
// from on channel ch (nil when the item names no channel). It is pure and
// checks only that the item can be shown faithfully and sent:
//
//   - an email-type item (EMAIL or COLD_OUTREACH) with recipients, a subject
//     and a body;
//   - every recipient, and the sender, a bare ASCII address (no IDN for
//     now), so a look-alike or invisible character cannot pass for another
//     address;
//   - a subject with visible text, of one line with no control, format (unicode.Cf, which holds
//     the bidi overrides and zero-width characters) or line-separator
//     characters, and no curly quotes, which would break the lead's quoting.
//
// The body is shown as it will be read: RenderBody's plain-text part, the
// text of the email's alternative part and the fallback for a client that
// shows no HTML. Every link in it is there as "text (address)", so the owner
// sees each address the HTML part will make clickable, and a link that goes
// out as plain text (an address that is not http, https or mailto, or an
// image) is counted in a line of its own. The body's invisible characters
// (Cf, line and paragraph separators, fillers such as U+3164, controls other
// than tab) are shown escaped, as \u202E: the card shows that they are there
// rather than letting them reorder or hide what is around them. The hash
// binds the markdown's exact bytes and the renderer's version, so the HTML
// and text that go out are the rendering the owner approved. A body that
// cannot be rendered is no card (ErrBodyNotRenderable, as a ValidationError).
//
// Whether the item may be sent (APPROVED, at the revision named, never
// SENT, unheld, on a sendable channel) is Approver.Prepare's to check.
func BuildCard(it gtm.Item, ch *gtm.Channel, from Account) (Card, error) {
	if !it.Format.EmailType() {
		return Card{}, gtm.ErrNotApproved
	}
	if len(it.EmailTo) == 0 {
		return Card{}, &gtm.ValidationError{Field: "email_to", Reason: "an email needs recipients"}
	}
	if strings.TrimSpace(it.BodyMD) == "" {
		return Card{}, &gtm.ValidationError{Field: "body_md", Reason: "an email needs a body"}
	}
	if err := checkSubject(it.EmailSubject); err != nil {
		return Card{}, err
	}
	// Sending trims both (gtm.NormalizeEmailText); a card for text sending
	// would change would show other than what goes out.
	if gtm.NormalizeEmailText(it.EmailSubject) != it.EmailSubject || gtm.NormalizeEmailText(it.BodyMD) != it.BodyMD {
		return Card{}, gtm.ErrEmailNotNormalized
	}
	for _, addr := range it.EmailTo {
		if checkAddress(addr) != nil {
			return Card{}, &gtm.ValidationError{Field: "email_to", Reason: "a recipient is one bare ASCII address"}
		}
	}
	if checkAddress(from.Address) != nil {
		return Card{}, ErrNoGmailAccount
	}
	if from.FromAddress != "" && checkAddress(from.FromAddress) != nil {
		return Card{}, gtm.ErrFromNotSendable
	}
	rendered, err := RenderBody(it.BodyMD)
	if err != nil {
		return Card{}, &gtm.ValidationError{Field: "body_md", Reason: err.Error()}
	}
	hash := CardHash(it, from)
	lines := []string{
		fmt.Sprintf("Send email “%s” to %s?", clip(it.EmailSubject, leadSubjectLimit), recipients(len(it.EmailTo))),
		"To: " + strings.Join(it.EmailTo, ", "),
		"Subject: " + it.EmailSubject,
		"From: " + fromRow(from, ch),
	}
	if !from.Thread.IsZero() {
		lines = append(lines, "Thread: a reply in the Gmail thread of an earlier email, to its newest message")
	}
	lines = append(lines,
		"Approval needed: Sending cannot be undone. The email goes out once, from the account shown, as an HTML message with the plain-text version shown here; each link goes to the address in parentheses. If the email or the account changes first, this approval no longer applies and nothing is sent.",
	)
	if rendered.Dropped > 0 {
		lines = append(lines, droppedNote(rendered.Dropped))
	}
	lines = append(lines, bodyLines(rendered.Text)...)
	lines = append(lines,
		"",
		cardDetailsHeading,
		"Operation: "+ToolName,
		"Item: "+it.ID,
		"Revision: "+strconv.FormatInt(int64(it.Revision), 10),
	)
	if t := from.Thread; !t.IsZero() {
		lines = append(lines, "Gmail thread: "+escapeInvisible(t.ThreadID), "In reply to: "+escapeInvisible(t.InReplyTo))
	}
	lines = append(lines, "Approval hash: "+hash)
	return Card{Title: strings.Join(lines, "\n"), Hash: hash, ItemID: it.ID, Revision: it.Revision}, nil
}

// droppedNote says that n links or images go out as plain text. It has no
// "Label: value" shape, so it is a note, not a row.
func droppedNote(n int) string {
	if n == 1 {
		return "1 link or image in the body is not sent as a link: only http, https and mailto addresses are, and no images. Its text is sent, without the address."
	}
	return strconv.Itoa(n) + " links or images in the body are not sent as links: only http, https and mailto addresses are, and no images. Their text is sent, without the addresses."
}

// fromRow names the account and how it was chosen: the channel's own
// connection, or the actor's default. A send as an alias reads "alias via
// mailbox".
func fromRow(from Account, ch *gtm.Channel) string {
	addr := from.Address
	if from.FromAddress != "" {
		addr = from.FromAddress + " via " + from.Address
	}
	switch {
	case ch == nil:
		return addr + " (Gmail, your default connection)"
	case ch.ConnectionID != "":
		return addr + " (Gmail, channel " + channelName(ch) + ")"
	default:
		return addr + " (Gmail, your default connection, channel " + channelName(ch) + ")"
	}
}

// channelName is ch's name on one line, its invisible characters escaped.
func channelName(ch *gtm.Channel) string {
	return clip(escapeInvisible(strings.Join(strings.Fields(ch.Name), " ")), leadSubjectLimit)
}

// checkSubject refuses a subject the card cannot show as it is sent.
func checkSubject(subject string) error {
	switch {
	case strings.IndexFunc(subject, func(r rune) bool { return !blankLooking(r) }) < 0:
		// Empty, or only characters that render as nothing (spaces, Hangul
		// fillers, the braille blank): a subject that reads as no subject.
		return &gtm.ValidationError{Field: "email_subject", Reason: "an email needs a subject with visible text"}
	case strings.IndexFunc(subject, func(r rune) bool { return unicode.IsControl(r) || invisible(r) }) >= 0:
		return &gtm.ValidationError{Field: "email_subject", Reason: "a subject is one line with no control, invisible or bidi characters"}
	case strings.ContainsAny(subject, "“”"):
		return &gtm.ValidationError{Field: "email_subject", Reason: "a subject may not contain curly double quotes (“ ”); use straight quotes"}
	}
	return nil
}

// checkAddress accepts one bare ASCII address, as net/mail parses it back
// unchanged: printable ASCII, no space or comma, an @.
func checkAddress(addr string) error {
	if addr == "" || !strings.Contains(addr, "@") {
		return errors.New("not an address")
	}
	for i := 0; i < len(addr); i++ {
		if c := addr[i]; c <= ' ' || c >= 0x7f || c == ',' {
			return errors.New("not a bare ASCII address")
		}
	}
	if a, err := mail.ParseAddress(addr); err != nil || a.Address != addr {
		return errors.New("not a bare address")
	}
	return nil
}

// invisible reports a rune that changes or hides text without showing
// itself: a format character (unicode.Cf: bidi overrides and isolates,
// zero-width joiners and spaces, the BOM, tag characters) or a line or
// paragraph separator.
func invisible(r rune) bool {
	return unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

// filler reports a character that is not a format character yet renders as
// nothing, or as a blank, wherever it stands: the combining grapheme joiner,
// the Hangul fillers, the Khmer inherent vowels, the braille blank, and the
// variation selectors.
func filler(r rune) bool {
	switch {
	case r == 0x034F, r == 0x115F, r == 0x1160, r == 0x17B4, r == 0x17B5,
		r == 0x2800, r == 0x3164, r == 0xFFA0:
		return true
	case r >= 0xFE00 && r <= 0xFE0F, r >= 0xE0100 && r <= 0xE01EF:
		return true
	}
	return false
}

// blankLooking reports a character that shows no visible mark: white space,
// an invisible character, a control or a filler.
func blankLooking(r rune) bool {
	return unicode.IsSpace(r) || invisible(r) || unicode.IsControl(r) || filler(r)
}

// shownEscaped reports a character the card shows as its escape.
func shownEscaped(r rune) bool {
	return invisible(r) || filler(r) || (unicode.IsControl(r) && r != '\t')
}

// escapeInvisible shows each invisible character, filler and control but
// tab as its escape (\u202E, \U000E0041).
func escapeInvisible(s string) string {
	if strings.IndexFunc(s, shownEscaped) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case !shownEscaped(r):
			b.WriteRune(r)
		case r > 0xFFFF:
			fmt.Fprintf(&b, "\\U%08X", r)
		default:
			fmt.Fprintf(&b, "\\u%04X", r)
		}
	}
	return b.String()
}

// bodyLines is body (the rendered plain text) as the card shows it: every
// line, blank ones too, behind bodyMarker, invisible characters escaped.
func bodyLines(body string) []string {
	raw := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	out := make([]string, len(raw))
	for i, line := range raw {
		line = escapeInvisible(strings.TrimRight(line, " \t"))
		if line == "" {
			out[i] = bodyMarker
			continue
		}
		out[i] = bodyMarker + " " + line
	}
	return out
}

func recipients(n int) string {
	if n == 1 {
		return "1 recipient"
	}
	return strconv.Itoa(n) + " recipients"
}
