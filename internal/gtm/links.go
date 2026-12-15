// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// Automatic UTM tagging, the service half
// (research/gtm/phase4/design-utm-attribution.md). utm.go is the pure
// tagger; this file decides whether an item's links are tagged and with
// what, and keeps a campaign's utm_campaign key.
//
// Tagging happens when an item is saved, in CreateItem and UpdateItem,
// before the agent-draft snapshot and before any auto-approval, so the body
// stored is the body reviewed, approved, hashed, sent and copied: a person
// approves the tags with the rest of the text, and no hash or card changes.
// A save tags only an item it leaves in DRAFT or REVIEW, and only one that
// was there or whose content the same save changed: relinking an approved
// item's campaign never retags it, and approving never adds tags the person
// did not see.
//
// It is off until the org turns it on (Settings.Links.TaggingEnabled), and
// tags nothing until the org has first-party domains. Nothing is backfilled:
// an existing item is tagged on its next save.
//
// The values (§4):
//
//	utm_source    the channel's override, else its key
//	utm_medium    the channel's override, else a standard medium from its
//	              types and the item's format (deriveMedium), so forge's
//	              channel grouping files the traffic where it belongs
//	utm_campaign  the campaign's key, assigned from its name when first needed
//	utm_content   the item's id; for an email (EMAIL, COLD_OUTREACH) the
//	              step of its sequence (step-1 for the first email, step-2
//	              for its follow-up …), never an id: an item id there names
//	              one recipient
//
// Left untagged: an item with tagging OFF, with no channel, on a channel the
// org skips (forum and community types by default; Channel.LinkTagging
// overrides per channel), on the org's own site (blog and website types: an
// internal link with UTMs overwrites the visitor's real source), and an
// email when the org's EmailContent is OFF.

// UTMTagging is whether an item's links are tagged (GtmUtmTagging value
// names).
type UTMTagging string

// UTMTagging values.
const (
	UTMTaggingAuto UTMTagging = "GTM_UTM_TAGGING_AUTO"
	UTMTaggingOff  UTMTagging = "GTM_UTM_TAGGING_OFF"
)

// UTMEmailContent is what an email's utm_content is (GtmUtmEmailContent
// value names).
type UTMEmailContent string

// UTMEmailContent values.
const (
	// UTMEmailContentCampaign is the email's step in its sequence (step-<n>).
	UTMEmailContentCampaign UTMEmailContent = "GTM_UTM_EMAIL_CONTENT_CAMPAIGN"
	// UTMEmailContentOff tags no email.
	UTMEmailContentOff UTMEmailContent = "GTM_UTM_EMAIL_CONTENT_OFF"
)

// ChannelLinkTagging is a channel's own say on tagging (GtmChannelLinkTagging
// value names): DEFAULT follows the org's skipped channel types.
type ChannelLinkTagging string

// ChannelLinkTagging values.
const (
	ChannelLinkTaggingDefault ChannelLinkTagging = "GTM_CHANNEL_LINK_TAGGING_DEFAULT"
	ChannelLinkTaggingTag     ChannelLinkTagging = "GTM_CHANNEL_LINK_TAGGING_TAG"
	ChannelLinkTaggingSkip    ChannelLinkTagging = "GTM_CHANNEL_LINK_TAGGING_SKIP"
)

// LinkSettings are the org's link tagging settings.
type LinkSettings struct {
	// TaggingEnabled turns tagging on for the org. Off by default.
	TaggingEnabled bool
	// SkipChannelTypes are the channel types whose items are never tagged,
	// unless the channel says otherwise.
	SkipChannelTypes []string
	// EmailContent is what an email's utm_content is, or OFF for no tags on
	// emails.
	EmailContent UTMEmailContent
}

// DefaultLinkSettings are an org's link settings before it saves any.
func DefaultLinkSettings() LinkSettings {
	return LinkSettings{SkipChannelTypes: slices.Clone(defaultUTMSkipChannelTypes), EmailContent: UTMEmailContentCampaign}
}

// defaultUTMSkipChannelTypes are the channel types never tagged by default:
// tracking parameters in a community post read as promotion.
var defaultUTMSkipChannelTypes = []string{"forum", "community"}

// LinkSettingsInput changes the org's link settings: a nil field is kept.
type LinkSettingsInput struct {
	TaggingEnabled   *bool
	SkipChannelTypes *[]string
	EmailContent     *UTMEmailContent
}

// ownSiteChannelTypes are channel types that are the org's own site.
var ownSiteChannelTypes = []string{"blog", "website"}

// utmSlug is a utm_source, utm_medium or utm_campaign value.
var (
	utmSlug        = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	utmCampaignKey = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

// maxCampaignKeyBase leaves room for a "-<n>" suffix within 64.
const maxCampaignKeyBase = 60

// Notes a save gives on Item.LinkNote.
const (
	noteItemOff     = "link tagging is off for this item"
	noteNoDomains   = "no first-party domain is set (Positioning & facts), so no link is tagged"
	noteNoChannel   = "the item has no channel, so no link is tagged"
	noteOwnSite     = "the channel is the org's own site, so its links are not tagged"
	noteEmailOff    = "links in emails are not tagged (GTM settings, Links)"
	noteSkipChannel = "links on this channel are not tagged (GTM settings, Links)"
)

func checkUTMTagging(field string, v UTMTagging) error {
	if v != UTMTaggingAuto && v != UTMTaggingOff {
		return invalid(field, "AUTO or OFF")
	}
	return nil
}

func checkChannelLinkTagging(v ChannelLinkTagging) error {
	switch v {
	case ChannelLinkTaggingDefault, ChannelLinkTaggingTag, ChannelLinkTaggingSkip:
		return nil
	}
	return invalid("link_tagging", "DEFAULT, TAG or SKIP")
}

// checkUTMOverride checks a channel's utm_source or utm_medium override;
// "" is derived.
func checkUTMOverride(field, v string) error {
	if v != "" && !utmSlug.MatchString(v) {
		return invalid(field, "lower-case letters, digits, - and _, at most 64, or empty to derive it")
	}
	return nil
}

func checkCampaignKey(v string) error {
	if !utmCampaignKey.MatchString(v) {
		return invalid("utm_campaign", "lower-case letters, digits and -, at most 64, starting with a letter or digit")
	}
	return nil
}

// linkTaggingOf reads a channel's utm_skip.
func linkTaggingOf(r *store.GtmChannel) ChannelLinkTagging {
	switch {
	case r.UtmSkip == nil:
		return ChannelLinkTaggingDefault
	case *r.UtmSkip:
		return ChannelLinkTaggingSkip
	}
	return ChannelLinkTaggingTag
}

// setLinkTagging writes a channel's utm_skip.
func setLinkTagging(r *store.GtmChannel, v ChannelLinkTagging) {
	switch v {
	case ChannelLinkTaggingSkip:
		t := true
		r.UtmSkip = &t
	case ChannelLinkTaggingTag:
		f := false
		r.UtmSkip = &f
	default:
		r.UtmSkip = nil
	}
}

func linkSettingsFromRow(r *store.GtmOrgSetting) LinkSettings {
	out := LinkSettings{TaggingEnabled: r.UtmTaggingEnabled, SkipChannelTypes: slices.Clone(r.UtmSkipChannelTypes), EmailContent: UTMEmailContent(r.UtmEmailContent)}
	if out.SkipChannelTypes == nil {
		out.SkipChannelTypes = []string{}
	}
	if out.EmailContent == "" {
		out.EmailContent = UTMEmailContentCampaign
	}
	return out
}

// linkSettings returns the org's link settings, the defaults when none is
// saved.
func (s *service) linkSettings(ctx context.Context, orgID string) (LinkSettings, error) {
	row, err := s.store.GetOrgSettings(ctx, orgID)
	switch {
	case errors.Is(err, ErrNotFound):
		return DefaultLinkSettings(), nil
	case err != nil:
		return LinkSettings{}, err
	}
	return linkSettingsFromRow(row), nil
}

// applyLinkSettings writes in onto row, checked. Turning tagging on needs
// first-party domains: they are what it tags.
func (s *service) applyLinkSettings(ctx context.Context, orgID string, row *store.GtmOrgSetting, in *LinkSettingsInput) error {
	if in == nil {
		return nil
	}
	if in.SkipChannelTypes != nil {
		if err := checkChannelTypes(*in.SkipChannelTypes); err != nil {
			var ve *ValidationError
			if errors.As(err, &ve) {
				return invalid("links.skip_channel_types", ve.Reason)
			}
			return err
		}
		row.UtmSkipChannelTypes = nonNil(slices.Clone(*in.SkipChannelTypes))
	}
	if in.EmailContent != nil {
		if *in.EmailContent != UTMEmailContentCampaign && *in.EmailContent != UTMEmailContentOff {
			return invalid("links.email_content", "CAMPAIGN or OFF")
		}
		row.UtmEmailContent = string(*in.EmailContent)
	}
	if in.TaggingEnabled != nil {
		if *in.TaggingEnabled && !row.UtmTaggingEnabled {
			fp, err := s.firstPartySources(ctx, orgID)
			if err != nil {
				return err
			}
			if len(fp.Domains) == 0 {
				return invalid("links.tagging_enabled", "set the org's first-party domains first (Positioning & facts): links to them are what is tagged")
			}
		}
		row.UtmTaggingEnabled = *in.TaggingEnabled
	}
	return nil
}

// deriveMedium is utm_medium for an item of format on a channel of types,
// as forge's channel grouping reads it (pkg/obsbuiltin/fragments.go):
// email for email and newsletter channels; for an ad, paid_social on a
// social channel and cpc elsewhere; social for social, video, forum and
// community channels; pr for a media pitch; referral otherwise.
func deriveMedium(types []string, format ItemFormat) string {
	has := func(ts ...string) bool {
		return slices.ContainsFunc(ts, func(t string) bool { return slices.Contains(types, t) })
	}
	switch {
	case has("email", "newsletter"):
		return "email"
	case format == FormatAd && has("social"):
		return "paid_social"
	case format == FormatAd:
		return "cpc"
	case has("social", "video", "forum", "community"):
		return "social"
	case format == FormatMediaPitch:
		return "pr"
	}
	return "referral"
}

// channelSkipped reports whether the org's settings, or the channel itself,
// keep the channel's items untagged.
func channelSkipped(ch *store.GtmChannel, set LinkSettings) bool {
	switch linkTaggingOf(ch) {
	case ChannelLinkTaggingSkip:
		return true
	case ChannelLinkTaggingTag:
		return false
	}
	return slices.ContainsFunc(ch.ChannelTypes, func(t string) bool { return slices.Contains(set.SkipChannelTypes, t) })
}

// tagItem tags row's body in place for a save, and returns the note the
// save's result carries ("" for none) and the org's first-party domains
// (for Item.TaggedLinks). row.ID must be set. On updates, prev's body and
// the agent snapshot receive the same automatic transformation so feedback
// attributes only the caller's edits, not tracking parameters.
func (s *service) tagItem(ctx context.Context, row, prev *store.GtmItem) (string, []string, error) {
	set, err := s.linkSettings(ctx, row.OrgID)
	if err != nil || !set.TaggingEnabled {
		return "", nil, err
	}
	fp, err := s.firstPartySources(ctx, row.OrgID)
	if err != nil {
		return "", nil, err
	}
	params, note, err := s.itemUTM(ctx, row, set, fp.Domains)
	if err != nil || note != "" {
		return note, fp.Domains, err
	}
	res := TagLinks(row.BodyMd, fp.Domains, params)
	row.BodyMd = res.Body
	if prev != nil && res.Tagged > 0 {
		prev.BodyMd = TagLinks(prev.BodyMd, fp.Domains, params).Body
		if row.AgentSavedAt != nil {
			row.AgentBodyMd = TagLinks(row.AgentBodyMd, fp.Domains, params).Body
		}
	}
	return strings.Join(res.Notes, "; "), fp.Domains, nil
}

// itemUTM is the tag for row's links, or the note saying why they are not
// tagged. The campaign key is assigned only when a link needs it.
func (s *service) itemUTM(ctx context.Context, row *store.GtmItem, set LinkSettings, domains []string) (UTMParams, string, error) {
	ch, note, err := s.tagChannel(ctx, row.OrgID, ItemFormat(row.Format), utmTaggingOf(row), deref(row.ChannelID), set, domains)
	if err != nil || note != "" || !untaggedLinks(row.BodyMd, domains) {
		return UTMParams{}, note, err
	}
	p := UTMParams{Source: ch.UtmSource, Medium: ch.UtmMedium, Content: row.ID}
	if p.Source == "" {
		p.Source = ch.Key
	}
	if p.Medium == "" {
		p.Medium = deriveMedium(ch.ChannelTypes, ItemFormat(row.Format))
	}
	if ItemFormat(row.Format).EmailType() {
		step, err := s.sequenceStep(ctx, row)
		if err != nil {
			return UTMParams{}, "", err
		}
		p.Content = "step-" + strconv.Itoa(step)
	}
	if row.CampaignID != nil {
		if p.Campaign, err = s.campaignKey(ctx, row.OrgID, *row.CampaignID); err != nil {
			return UTMParams{}, "", err
		}
	}
	return p, "", nil
}

// tagChannel is the channel an item of format on channelID is tagged for,
// or the note saying why it is not. It writes nothing.
func (s *service) tagChannel(ctx context.Context, orgID string, format ItemFormat, tagging UTMTagging, channelID string, set LinkSettings, domains []string) (*store.GtmChannel, string, error) {
	switch {
	case tagging == UTMTaggingOff:
		return nil, noteItemOff, nil
	case format.EmailType() && set.EmailContent == UTMEmailContentOff:
		return nil, noteEmailOff, nil
	case len(domains) == 0:
		return nil, noteNoDomains, nil
	case channelID == "":
		return nil, noteNoChannel, nil
	}
	ch, err := s.store.GetChannel(ctx, orgID, channelID)
	if err != nil {
		return nil, "", s.notFound(ctx, err, "channel", channelID)
	}
	switch {
	case slices.ContainsFunc(ch.ChannelTypes, func(t string) bool { return slices.Contains(ownSiteChannelTypes, t) }):
		return nil, noteOwnSite, nil
	case channelSkipped(ch, set):
		return nil, noteSkipChannel, nil
	}
	return ch, "", nil
}

// untaggedLinks reports whether body has a first-party link with no utm_*.
func untaggedLinks(body string, domains []string) bool {
	return TagLinks(body, domains, UTMParams{Content: "x"}).Tagged > 0
}

// sequenceStep is an email's place in its sequence: 1 for a first email, 2
// for its follow-up, and so on up the follow_up_of_item_id chain.
func (s *service) sequenceStep(ctx context.Context, row *store.GtmItem) (int, error) {
	step, up := 1, row.FollowUpOfItemID
	for up != nil && step <= maxFollowUpDepth {
		parent, err := s.store.GetItem(ctx, row.OrgID, *up)
		if errors.Is(err, ErrNotFound) {
			break
		}
		if err != nil {
			return 0, err
		}
		step++
		up = parent.FollowUpOfItemID
	}
	return step, nil
}

// campaignKey returns the campaign's utm_campaign key, assigning one made
// from its name the first time: the slug, or the slug with "-2", "-3" …
// when another campaign of the org has (or had) it.
func (s *service) campaignKey(ctx context.Context, orgID, campaignID string) (string, error) {
	c, err := s.store.GetCampaign(ctx, orgID, campaignID)
	if err != nil {
		return "", s.notFound(ctx, err, "campaign", campaignID)
	}
	if c.UtmCampaign != "" {
		return c.UtmCampaign, nil
	}
	base := slugCampaignKey(c.Name)
	for n := 1; n <= 100; n++ {
		key := base
		if n > 1 {
			key = fmt.Sprintf("%s-%d", base, n)
		}
		owner, err := s.store.GetCampaignUTMKey(ctx, orgID, key)
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return "", err
		case owner.CampaignID != campaignID:
			continue
		}
		if err := s.store.SetCampaignUTMKey(ctx, orgID, campaignID, key, s.now()); err != nil {
			return "", err
		}
		return key, nil
	}
	return "", invalid("utm_campaign", "no free key from the campaign's name: set one on the campaign")
}

// slugCampaignKey is a campaign name as a utm_campaign key: lower-case
// letters and digits, every other run of characters one "-"; "campaign" for
// a name with none.
func slugCampaignKey(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			dash = true
			continue
		}
		sep := dash && b.Len() > 0
		if n := b.Len() + 1; n > maxCampaignKeyBase || sep && n+1 > maxCampaignKeyBase {
			break
		}
		if sep {
			b.WriteByte('-')
		}
		dash = false
		b.WriteRune(r)
	}
	out := b.String()
	if out == "" {
		return "campaign"
	}
	return out
}

// renameCampaignKey sets row's key to key, recorded in its key history; a
// key another campaign of the org has, or had, is refused.
func (s *service) renameCampaignKey(ctx context.Context, row *store.GtmCampaign, key string) error {
	if key == row.UtmCampaign {
		return nil
	}
	owner, err := s.store.GetCampaignUTMKey(ctx, row.OrgID, key)
	switch {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		return err
	case owner.CampaignID != row.ID:
		name := owner.CampaignID
		if c, err := s.store.GetCampaign(ctx, row.OrgID, owner.CampaignID); err == nil {
			name = c.Name
		}
		return invalid("utm_campaign", "already used by "+name)
	}
	row.UtmCampaign = key
	return nil
}

// readItemLinks fills out's link fields on a read: the tagged links count
// and, when none is tagged, the note saying why (only once the org tags
// links). They are display only, so a read that cannot fill them leaves
// them unset rather than fail.
func (s *service) readItemLinks(ctx context.Context, out *Item) {
	if err := s.fillItemLinks(ctx, out); err != nil {
		s.log.DebugContext(ctx, "gtm: item link fields not read", "item_id", out.ID, "error", err)
		out.TaggedLinks, out.LinkNote = 0, ""
	}
}

func (s *service) fillItemLinks(ctx context.Context, out *Item) error {
	set, err := s.linkSettings(ctx, out.OrgID)
	if err != nil || !set.TaggingEnabled {
		return err
	}
	fp, err := s.firstPartySources(ctx, out.OrgID)
	if err != nil {
		return err
	}
	if out.TaggedLinks = CountTaggedLinks(out.BodyMD, fp.Domains); out.TaggedLinks > 0 {
		return nil
	}
	_, out.LinkNote, err = s.tagChannel(ctx, out.OrgID, out.Format, out.UTMTagging, out.ChannelID, set, fp.Domains)
	return err
}

// recordCampaignKey records row's key in the org's key history, once row
// is stored; nothing for a campaign with no key.
func (s *service) recordCampaignKey(ctx context.Context, row *store.GtmCampaign, at time.Time) error {
	if row.UtmCampaign == "" {
		return nil
	}
	return s.store.RecordCampaignUTMKey(ctx, &store.GtmCampaignUtmKey{OrgID: row.OrgID, UtmCampaign: row.UtmCampaign, CampaignID: row.ID, CreatedAt: at})
}

// itemLinks fills a save's or a read's link fields on out: the tagged
// links count and the note.
func itemLinks(out *Item, body string, domains []string, note string) {
	out.TaggedLinks = CountTaggedLinks(body, domains)
	out.LinkNote = note
}
