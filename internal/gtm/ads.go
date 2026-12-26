// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/gtm/adspec"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

// GTM ads (research/gtm/phase4/design-mcp-approval-and-ads.md §3). An ad is
// an AD item plus its platform spec (gtm_ad_specs): the exact create call an
// agent or a person drafted, checked and forced paused by adspec. Nothing
// reaches the platform but through a person's press on a card that shows the
// exact calls and is bound to them by a hash (the ad's NextPress.Hash):
//
//   - Create paused (DRAFT): any GTM member who is a person. It creates the
//     platform campaign paused (Reddit: then sets its budget), reads it
//     back, and approves the AD item.
//   - Activate (PAUSED): an org owner or admin. It reads the campaign back
//     first, and starts it only when it is paused, within the ad's caps and
//     within its dates. It arms one pause of the campaign at the lifetime
//     cap, which the ads-results sync runs (ads_results.go).
//   - Pause (ACTIVE, or FAILED with a campaign): any GTM member who is a
//     person. No cap check.
//
// Every press re-checks the caps (the ad's and the org's) before its calls,
// records them in gtm_ad_actions before they are made, and holds the ad
// (CREATING, UPDATING) while they run, so a second press cannot overlap.

// MaxAdsPerSync caps how many ads a list reads, and is the page size a
// sync reads all its ads in.
const MaxAdsPerSync = 200

// Lengths stored for what a platform answered.
const (
	maxAdActionResult = 16 << 10
	maxAdError        = 2000
)

// adHashVersion opens every ad hash; a format change changes it, so an old
// card never matches a new hash by accident.
const adHashVersion = "gtm-ad-v1"

// adHash is the lowercase hex SHA-256 of the parts, each written as an
// 8-byte big-endian length then its bytes (no two inputs encode the same).
func adHash(parts ...string) string {
	h := sha256.New()
	for _, p := range append([]string{adHashVersion}, parts...) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		h.Write(n[:])
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// adSpecHash binds the ad as drafted and its item's revision: any change to
// either, the item's text included, stales every card of the ad.
func adSpecHash(row *store.GtmAdSpec, itemRevision int32) string {
	return adHash(
		row.ID, row.ItemID, strconv.FormatInt(int64(itemRevision), 10), row.Platform, row.AccountID, row.ConnectionID,
		row.CreateAction, toolinput.ArgsHash(row.CreateAction, rawArgs(row.CreateArgs)),
		row.BudgetAction, toolinput.ArgsHash(row.BudgetAction, rawArgs(row.BudgetArgs)),
		row.Currency, strconv.FormatInt(row.DailyCapMinor, 10), strconv.FormatInt(row.LifetimeCapMinor, 10),
		dateString(row.StartsOn), dateString(row.EndsOn), row.FinalURL, row.PlatformCampaignID,
	)
}

// callsHash binds a list of calls.
func callsHash(calls []AdCall) []string {
	out := make([]string, 0, 2*len(calls))
	for _, c := range calls {
		out = append(out, c.Action, toolinput.ArgsHash(c.Action, c.Args))
	}
	return out
}

func rawArgs(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func parseDay(field, v string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.DateOnly, v)
	if err != nil {
		return nil, invalid(field, "must be a date, YYYY-MM-DD")
	}
	return &t, nil
}

// today is the service clock's date, UTC.
func (s *service) today() time.Time {
	n := s.now()
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

func adCall(action string, args map[string]any) AdCall {
	return AdCall{Action: action, Tool: adspec.Tool(action), Args: args}
}

// adDraft is row as adspec checks it.
func adDraft(row *store.GtmAdSpec) (adspec.Draft, error) {
	p, ok := AdPlatform(row.Platform).Spec()
	if !ok {
		return adspec.Draft{}, invalid("platform", "is not an ad platform Reliant supports")
	}
	return adspec.Draft{
		Platform: p, AccountID: row.AccountID, CreateArgs: rawArgs(row.CreateArgs), BudgetArgs: rawArgs(row.BudgetArgs),
		Currency: row.Currency, DailyCapMinor: row.DailyCapMinor, LifetimeCapMinor: row.LifetimeCapMinor,
		StartsOn: row.StartsOn, EndsOn: row.EndsOn,
	}, nil
}

// adSpecError is adspec's refusal as the domain's ValidationError.
func adSpecError(err error) error {
	var e *adspec.Error
	if errors.As(err, &e) {
		return invalid(e.Field, e.Message)
	}
	return err
}

// checkOrgCaps holds an ad's caps to the org's: nil when within them.
func checkOrgCaps(row *store.GtmAdSpec, caps *store.GtmAdCap) string {
	switch {
	case caps == nil:
		return "The organization has no ad caps yet: an owner or admin sets them in GTM settings first."
	case caps.MaxDailyMinor == 0 && caps.MaxLifetimeMinor == 0:
		return "Ads are off for the organization (its ad caps are 0)."
	case caps.Currency != row.Currency:
		return fmt.Sprintf("The organization's ad caps are in %s; this ad's budget is in %s.", caps.Currency, row.Currency)
	case row.DailyCapMinor > caps.MaxDailyMinor:
		return fmt.Sprintf("The ad's daily cap (%s) is above the organization's (%s).", money(row.DailyCapMinor, row.Currency), money(caps.MaxDailyMinor, caps.Currency))
	case row.LifetimeCapMinor > caps.MaxLifetimeMinor:
		return fmt.Sprintf("The ad's lifetime cap (%s) is above the organization's (%s).", money(row.LifetimeCapMinor, row.Currency), money(caps.MaxLifetimeMinor, caps.Currency))
	}
	return ""
}

// money renders minor units of currency for a sentence: "USD 12.50".
func money(minor int64, currency string) string {
	exp := adspec.MinorExponent(currency)
	if exp == 0 {
		return currency + " " + strconv.FormatInt(minor, 10)
	}
	div := int64(1)
	for range exp {
		div *= 10
	}
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	return fmt.Sprintf("%s %s%d.%0*d", currency, sign, minor/div, exp, minor%div)
}

// adPress computes the press row waits for, with its calls and hash, or nil
// for none. It runs adspec's checks again on what is stored, so a press is
// blocked (BlockedReason) by anything that would refuse it.
func (s *service) adPress(row *store.GtmAdSpec, item *store.GtmItem, caps *store.GtmAdCap) *AdPress {
	spec := adSpecHash(row, item.Revision)
	p, _ := AdPlatform(row.Platform).Spec()
	status := AdStatus(row.Status)
	hasCampaign := row.PlatformCampaignID != ""
	var press *AdPress
	switch {
	case status == AdDraft || (status == AdFailed && !hasCampaign):
		calls := []AdCall{adCall(row.CreateAction, rawArgs(row.CreateArgs))}
		if row.BudgetAction != "" {
			// The budget call names the campaign the create makes: the
			// card shows where it goes.
			args := rawArgs(row.BudgetArgs)
			if _, budgetArgs, ok := adspec.BudgetCall(p, row.AccountID, "<the new campaign>", args); ok {
				args = budgetArgs
			}
			calls = append(calls, adCall(row.BudgetAction, args))
		}
		press = &AdPress{Kind: AdPressCreatePaused, Calls: calls,
			Hash: adHash(append([]string{"create", spec}, callsHash(calls)...)...)}
		if p == adspec.XAds {
			press.Note = adspec.ActivationBlock(p, row.EndsOn != nil)
		}
		switch ItemStatus(item.Status) {
		case ItemReview, ItemApproved:
		default:
			press.BlockedReason = "The ad's item is not in review: move it to review first."
		}
		// The press approves the item, and an email is only its reviewer's
		// to approve (onlyReviewer).
		if ItemFormat(item.Format) != FormatAd {
			press.BlockedReason = "The ad's item is no longer an ad: change its format back to ad first."
		}
		if d, err := adDraft(row); err != nil {
			press.BlockedReason = err.Error()
		} else if _, err := adspec.Prepare(d, s.today()); err != nil {
			press.BlockedReason = adSpecError(err).Error()
		}
	case status == AdPaused:
		action, args := adspec.StatusCall(p, row.AccountID, row.PlatformCampaignID, true)
		pauseAction, pauseArgs := adspec.StatusCall(p, row.AccountID, row.PlatformCampaignID, false)
		calls := []AdCall{adCall(action, args)}
		press = &AdPress{Kind: AdPressActivate, Calls: calls, NeedsAdmin: true,
			Hash: adHash(append(append([]string{"activate", spec}, callsHash(calls)...), callsHash([]AdCall{adCall(pauseAction, pauseArgs)})...)...),
			Note: fmt.Sprintf("Before starting it, Reliant reads the campaign back: it must be paused and within its caps. Pressing also approves one pause of this campaign (%s) when its synced spend reaches the lifetime cap of %s.",
				adspec.Tool(pauseAction), money(row.LifetimeCapMinor, row.Currency)),
		}
		today := s.today()
		switch {
		case adspec.ActivationBlock(p, row.EndsOn != nil) != "":
			press.BlockedReason = adspec.ActivationBlock(p, row.EndsOn != nil)
		case row.StartsOn != nil && today.Before(*row.StartsOn):
			press.BlockedReason = "The ad starts on " + dateString(row.StartsOn) + "; activate it on or after that day."
		case row.EndsOn != nil && today.After(*row.EndsOn):
			press.BlockedReason = "The ad ended on " + dateString(row.EndsOn) + "."
		}
	case status == AdActive || (status == AdFailed && hasCampaign):
		action, args := adspec.StatusCall(p, row.AccountID, row.PlatformCampaignID, false)
		calls := []AdCall{adCall(action, args)}
		press = &AdPress{Kind: AdPressPause, Calls: calls, Hash: adHash(append([]string{"pause", spec}, callsHash(calls)...)...)}
		return press
	default:
		return nil
	}
	if press.BlockedReason == "" {
		press.BlockedReason = checkOrgCaps(row, caps)
	}
	return press
}

// adFromRow is row as clients see it.
func (s *service) adFromRow(row *store.GtmAdSpec, item *store.GtmItem, caps *store.GtmAdCap, spend AdSpend) Ad {
	a := Ad{
		ID: row.ID, ItemID: row.ItemID, CampaignID: deref(row.CampaignID), Platform: AdPlatform(row.Platform),
		AccountID: row.AccountID, ConnectionID: row.ConnectionID, Create: adCall(row.CreateAction, rawArgs(row.CreateArgs)),
		Currency: row.Currency, DailyCapMinor: row.DailyCapMinor, LifetimeCapMinor: row.LifetimeCapMinor,
		StartsOn: dateString(row.StartsOn), EndsOn: dateString(row.EndsOn), FinalURL: row.FinalURL,
		Status: AdStatus(row.Status), PlatformCampaignID: row.PlatformCampaignID, Revision: row.Revision,
		AutoPauseArmed: row.AutoPauseHash != "" && row.AutoPauseUsedAt == nil,
		Spend:          spend, LastError: row.LastError, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt,
		ActivatedBy: row.ActivatedBy, ActivatedAt: row.ActivatedAt, UpdatedAt: row.UpdatedAt,
	}
	if row.BudgetAction != "" {
		c := adCall(row.BudgetAction, rawArgs(row.BudgetArgs))
		a.Budget = &c
	}
	if item != nil {
		a.NextPress = s.adPress(row, item, caps)
		if a.NextPress != nil && a.NextPress.Kind == AdPressActivate && spend.SpendMinor >= row.LifetimeCapMinor {
			a.NextPress.BlockedReason = adLifetimeSpent
		}
	}
	return a
}

// adCaps reads the org's caps; nil when none.
func (s *service) adCaps(ctx context.Context, orgID string) (*store.GtmAdCap, error) {
	caps, err := s.store.GetAdCaps(ctx, orgID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return caps, err
}

// ListAds implements Service.
func (s *service) ListAds(ctx context.Context, actor Actor, in ListAdsInput) (ListAdsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListAdsResult{}, err
	}
	rows, err := s.store.ListAdSpecs(ctx, actor.OrgID, in.CampaignID, in.ItemID, MaxAdsPerSync)
	if err != nil {
		return ListAdsResult{}, err
	}
	caps, err := s.adCaps(ctx, actor.OrgID)
	if err != nil {
		return ListAdsResult{}, err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	spend, err := s.store.AdSpendTotals(ctx, actor.OrgID, ids, time.Time{}, time.Time{})
	if err != nil {
		return ListAdsResult{}, err
	}
	out := ListAdsResult{Ads: make([]Ad, 0, len(rows))}
	for _, r := range rows {
		item, err := s.store.GetItem(ctx, actor.OrgID, r.ItemID)
		if err != nil {
			return ListAdsResult{}, err
		}
		out.Ads = append(out.Ads, s.adFromRow(r, item, caps, spend[r.ID]))
	}
	if caps != nil {
		c := adCapsFromRow(caps)
		out.Caps = &c
	}
	return out, nil
}

func adCapsFromRow(r *store.GtmAdCap) AdCaps {
	return AdCaps{Currency: r.Currency, MaxDailyMinor: r.MaxDailyMinor, MaxLifetimeMinor: r.MaxLifetimeMinor, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt}
}

// SaveAdDraft implements Service.
func (s *service) SaveAdDraft(ctx context.Context, actor Actor, in SaveAdDraftInput) (Ad, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Ad{}, err
	}
	platform, ok := in.Platform.Spec()
	if !ok {
		return Ad{}, invalid("platform", "must be one of Google Ads, Meta Ads, OpenAI Ads, X Ads, LinkedIn Ads or Reddit Ads")
	}
	if err := firstErr(
		checkID("item_id", in.ItemID),
		checkID("connection_id", in.ConnectionID),
		checkLen("account_id", in.AccountID, 1, 128),
		checkLen("final_url", in.FinalURL, 0, 2048),
	); err != nil {
		return Ad{}, err
	}
	if in.ExpectedRevision < 0 {
		return Ad{}, invalid("expected_revision", "must be 0 or more")
	}
	if in.FinalURL != "" {
		if u, err := url.Parse(in.FinalURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return Ad{}, invalid("final_url", "must be an https URL")
		}
	}
	startsOn, err := parseDay("starts_on", in.StartsOn)
	if err != nil {
		return Ad{}, err
	}
	endsOn, err := parseDay("ends_on", in.EndsOn)
	if err != nil {
		return Ad{}, err
	}
	if s.connections != nil {
		state, err := s.connections.State(ctx, actor, CognyIntegration, in.ConnectionID)
		if err == nil && state == ConnectionNotConnected {
			return Ad{}, invalid("connection_id", "is not a live Cogny connection of this organization or yours")
		}
	}
	prepared, err := adspec.Prepare(adspec.Draft{
		Platform: platform, AccountID: in.AccountID, CreateArgs: in.CreateArgs, BudgetArgs: in.BudgetArgs,
		Currency: in.Currency, DailyCapMinor: in.DailyCapMinor, LifetimeCapMinor: in.LifetimeCapMinor,
		StartsOn: startsOn, EndsOn: endsOn,
	}, s.today())
	if err != nil {
		return Ad{}, adSpecError(err)
	}
	createArgs, err := json.Marshal(prepared.CreateArgs)
	if err != nil {
		return Ad{}, invalid("create_arguments", "cannot be stored: "+err.Error())
	}
	var budgetArgs json.RawMessage
	if prepared.BudgetArgs != nil {
		if budgetArgs, err = json.Marshal(prepared.BudgetArgs); err != nil {
			return Ad{}, invalid("budget_arguments", "cannot be stored: "+err.Error())
		}
	}
	now := s.now()
	var saved *store.GtmAdSpec
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		item, err := s.store.GetItem(ctx, actor.OrgID, in.ItemID)
		if err != nil {
			return s.notFound(ctx, err, "item", in.ItemID)
		}
		switch {
		case ItemFormat(item.Format) != FormatAd:
			return invalid("item_id", "is not an AD item")
		case ItemStatus(item.Status) != ItemDraft && ItemStatus(item.Status) != ItemReview:
			return invalid("item_id", "the item is past review; an ad is drafted on a DRAFT or REVIEW item")
		}
		finalURL, err := s.tagAdURL(ctx, item, in.FinalURL)
		if err != nil {
			return err
		}
		row, err := s.store.GetAdSpecByItem(ctx, actor.OrgID, in.ItemID)
		switch {
		case errors.Is(err, ErrNotFound):
			if in.ExpectedRevision != 0 {
				return s.notFound(ctx, ErrNotFound, "ad", in.ItemID)
			}
			row = &store.GtmAdSpec{
				ID: ulid.Make().String(), OrgID: actor.OrgID, ItemID: item.ID, Status: string(AdDraft),
				Revision: 1, CreatedBy: actor.UserID, CreatedAt: now,
			}
		case err != nil:
			return err
		default:
			if in.ExpectedRevision != row.Revision {
				return conflict(row.ID, in.ExpectedRevision, row.Revision)
			}
			if st := AdStatus(row.Status); st != AdDraft && (st != AdFailed || row.PlatformCampaignID != "") {
				return adRefused("The ad's campaign exists on the platform; change it there, or pause it here.")
			}
		}
		row.CampaignID = item.CampaignID
		row.Platform, row.AccountID, row.ConnectionID = string(in.Platform), in.AccountID, in.ConnectionID
		row.CreateAction, row.CreateArgs = adspec.CreateAction(platform), createArgs
		row.BudgetAction, row.BudgetArgs = adspec.BudgetAction(platform), budgetArgs
		row.Currency, row.DailyCapMinor, row.LifetimeCapMinor = in.Currency, in.DailyCapMinor, in.LifetimeCapMinor
		row.StartsOn, row.EndsOn, row.FinalURL = startsOn, endsOn, finalURL
		row.Status, row.LastError = string(AdDraft), ""
		row.UpdatedBy, row.UpdatedAt = actor.UserID, now
		if row.Revision == 1 && in.ExpectedRevision == 0 {
			if err := s.store.CreateAdSpec(ctx, row); err != nil {
				if errors.Is(err, ErrRevisionConflict) {
					return conflict(row.ID, 0, 1)
				}
				return err
			}
		} else if err := s.store.UpdateAdSpec(ctx, row, in.ExpectedRevision); err != nil {
			return err
		}
		saved = row
		return nil
	})
	if err != nil {
		return Ad{}, err
	}
	return s.loadAd(ctx, actor.OrgID, saved.ID)
}

// CognyIntegration is the integration id of the Cogny catalog integration
// an ad's calls go through.
const CognyIntegration = "cogny"

// tagAdURL is finalURL with the AD item's UTM tags when the org tags links
// and the URL is first-party (links.go), else as given.
func (s *service) tagAdURL(ctx context.Context, item *store.GtmItem, finalURL string) (string, error) {
	if finalURL == "" {
		return "", nil
	}
	set, err := s.linkSettings(ctx, item.OrgID)
	if err != nil || !set.TaggingEnabled {
		return finalURL, err
	}
	fp, err := s.firstPartySources(ctx, item.OrgID)
	if err != nil {
		return finalURL, err
	}
	probe := *item
	probe.BodyMd = finalURL
	params, note, err := s.itemUTM(ctx, &probe, set, fp.Domains)
	if err != nil || note != "" {
		return finalURL, err
	}
	return TagLinks(finalURL, fp.Domains, params).Body, nil
}

// loadAd reads one ad as clients see it.
func (s *service) loadAd(ctx context.Context, orgID, id string) (Ad, error) {
	row, err := s.store.GetAdSpec(ctx, orgID, id)
	if err != nil {
		return Ad{}, s.notFound(ctx, err, "ad", id)
	}
	item, err := s.store.GetItem(ctx, orgID, row.ItemID)
	if err != nil {
		return Ad{}, s.notFound(ctx, err, "item", row.ItemID)
	}
	caps, err := s.adCaps(ctx, orgID)
	if err != nil {
		return Ad{}, err
	}
	spend, err := s.store.AdSpendTotals(ctx, orgID, []string{row.ID}, time.Time{}, time.Time{})
	if err != nil {
		return Ad{}, err
	}
	return s.adFromRow(row, item, caps, spend[row.ID]), nil
}

// SetAdCaps implements Service.
func (s *service) SetAdCaps(ctx context.Context, actor Actor, in SetAdCapsInput) (AdCaps, error) {
	if err := s.admit(ctx, actor); err != nil {
		return AdCaps{}, err
	}
	if !actor.Person() {
		return AdCaps{}, personOnly("set the organization's ad caps")
	}
	if err := s.requireAdmin(ctx, actor, "set the organization's ad caps"); err != nil {
		return AdCaps{}, err
	}
	switch {
	case !isCurrency(in.Currency):
		return AdCaps{}, invalid("currency", "must be an ISO 4217 code, such as USD")
	case in.MaxDailyMinor < 0 || in.MaxLifetimeMinor < 0:
		return AdCaps{}, invalid("max_daily_minor", "must be 0 or more")
	case in.MaxLifetimeMinor < in.MaxDailyMinor:
		return AdCaps{}, invalid("max_lifetime_minor", "must be at least the daily cap")
	}
	row := &store.GtmAdCap{OrgID: actor.OrgID, Currency: in.Currency, MaxDailyMinor: in.MaxDailyMinor,
		MaxLifetimeMinor: in.MaxLifetimeMinor, UpdatedBy: actor.UserID, UpdatedAt: s.now()}
	if err := s.store.PutAdCaps(ctx, row); err != nil {
		return AdCaps{}, err
	}
	return adCapsFromRow(row), nil
}

func isCurrency(c string) bool {
	if len(c) != 3 {
		return false
	}
	for _, r := range c {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// requireAdmin is nil when the actor is an owner or admin of their org;
// without an OrgAdmins every such act is refused.
func (s *service) requireAdmin(ctx context.Context, actor Actor, action string) error {
	if s.admins == nil {
		return personOnlyAdmin(action)
	}
	return s.admins.RequireAdmin(ctx, actor.UserID, actor.OrgID, action)
}

func personOnlyAdmin(action string) error {
	return &PersonOnlyError{Action: action + " (an organization owner or admin's act)"}
}

// beginPress loads the ad and its item, checks the press is the one the ad
// waits for, of kind, at the hash the card showed, and not blocked; then, in
// the same transaction, holds the ad (hold status), records the action, and
// lets mark change the rows. It returns the ad and the press.
func (s *service) beginPress(ctx context.Context, actor Actor, in AdPressInput, kind AdPressKind, hold AdStatus,
	mark func(ctx context.Context, row *store.GtmAdSpec, item *store.GtmItem, press *AdPress) error,
	run *adspec.Observed,
) (*store.GtmAdSpec, *AdPress, string, error) {
	if err := firstErr(checkID("id", in.AdID), checkLen("expected_hash", in.ExpectedHash, 1, 128)); err != nil {
		return nil, nil, "", err
	}
	var (
		row      *store.GtmAdSpec
		press    *AdPress
		actionID string
	)
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		var err error
		row, err = s.store.GetAdSpec(ctx, actor.OrgID, in.AdID)
		if err != nil {
			return s.notFound(ctx, err, "ad", in.AdID)
		}
		if st := AdStatus(row.Status); st == AdCreating || st == AdUpdating {
			return ErrAdBusy
		}
		item, err := s.store.GetItem(ctx, actor.OrgID, row.ItemID)
		if err != nil {
			return s.notFound(ctx, err, "item", row.ItemID)
		}
		caps, err := s.adCaps(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		press = s.adPress(row, item, caps)
		switch {
		case press == nil || press.Kind != kind:
			return ErrAdNoPress
		case subtle.ConstantTimeCompare([]byte(press.Hash), []byte(in.ExpectedHash)) != 1:
			return ErrAdCardStale
		case press.BlockedReason != "" && kind != AdPressPause:
			return adRefused(press.BlockedReason)
		}
		if mark != nil {
			if err := mark(ctx, row, item, press); err != nil {
				return err
			}
		}
		calls, err := json.Marshal(callsRecord(press.Calls))
		if err != nil {
			return err
		}
		expected := row.Revision
		row.Status, row.LastError, row.UpdatedBy, row.UpdatedAt = string(hold), "", actor.UserID, s.now()
		if err := s.store.UpdateAdSpec(ctx, row, expected); err != nil {
			return err
		}
		actionID = ulid.Make().String()
		action := &store.GtmAdAction{
			ID: actionID, OrgID: actor.OrgID, AdID: row.ID, Kind: string(kind), Calls: calls,
			ArgsHash: press.Hash, DecidedBy: actor.UserID, DecidedAt: s.now(),
		}
		if run != nil {
			if run.HasDaily {
				action.DailyMinor = run.DailyMinor
			}
			if run.HasLifetime {
				action.LifetimeMinor = run.LifetimeMinor
			}
			if run.HasEnd {
				end := run.EndsOn
				action.EndsOn = &end
			}
		}
		return s.store.InsertAdAction(ctx, action)
	})
	if err != nil {
		return nil, nil, "", err
	}
	return row, press, actionID, nil
}

type adCallRecord struct {
	Action    string         `json:"action"`
	Arguments map[string]any `json:"arguments"`
}

func callsRecord(calls []AdCall) []adCallRecord {
	out := make([]adCallRecord, 0, len(calls))
	for _, c := range calls {
		out = append(out, adCallRecord{Action: c.Action, Arguments: c.Args})
	}
	return out
}

// settle writes the ad's outcome after its calls (a fresh read at its
// current revision: the hold kept anyone else off it) and the action's.
func (s *service) settle(ctx context.Context, actor Actor, row *store.GtmAdSpec, actionID string, results []string, callErr string, set func(r *store.GtmAdSpec)) error {
	now := s.now()
	if err := s.store.FinishAdAction(context.WithoutCancel(ctx), actor.OrgID, actionID, strings.Join(results, "\n---\n"), callErr, now); err != nil {
		s.log.WarnContext(ctx, "gtm: an ad action's outcome was not recorded", "ad_id", row.ID, "action_id", actionID, "error", err)
	}
	cur, err := s.store.GetAdSpec(context.WithoutCancel(ctx), actor.OrgID, row.ID)
	if err != nil {
		return err
	}
	expected := cur.Revision
	set(cur)
	cur.LastError = clip(cur.LastError, maxAdError)
	cur.UpdatedBy, cur.UpdatedAt = actor.UserID, now
	return s.store.UpdateAdSpec(context.WithoutCancel(ctx), cur, expected)
}

// callAd makes one call; outcome says how it went for the ad's record.
func (s *service) callAd(ctx context.Context, actor Actor, row *store.GtmAdSpec, c AdCall) (AdCallResult, adOutcome) {
	res, err := s.ads.Call(ctx, actor, AdCallInput{ConnectionID: row.ConnectionID, Action: c.Action, Args: c.Args})
	switch {
	case err != nil && errors.Is(err, ErrAdCallNotMade):
		return res, adOutcome{kind: outcomeNotMade, msg: err.Error()}
	case err != nil:
		s.log.WarnContext(ctx, "gtm: an ad call's outcome is unknown", "ad_id", row.ID, "action", c.Action, "error", err)
		return res, adOutcome{kind: outcomeUnknown, msg: "the platform did not answer"}
	case res.IsError && res.Uncertain:
		s.log.WarnContext(ctx, "gtm: an ad call's outcome is unknown", "ad_id", row.ID, "action", c.Action, "error", clip(res.Text, 200))
		return res, adOutcome{kind: outcomeUnknown, msg: "the platform did not answer"}
	case res.IsError:
		return res, adOutcome{kind: outcomeRefused, msg: clip(strings.TrimSpace(res.Text), 500)}
	}
	return res, adOutcome{kind: outcomeOK}
}

type outcomeKind int

const (
	outcomeOK outcomeKind = iota
	outcomeNotMade
	outcomeRefused
	outcomeUnknown
)

type adOutcome struct {
	kind outcomeKind
	msg  string
}

func platformName(row *store.GtmAdSpec) string {
	if p, ok := AdPlatform(row.Platform).Spec(); ok {
		return p.DisplayName()
	}
	return "the platform"
}

// CreateAdPaused implements Service.
func (s *service) CreateAdPaused(ctx context.Context, actor Actor, in AdPressInput) (Ad, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Ad{}, err
	}
	if !actor.Person() {
		return Ad{}, personOnly("create an ad's campaign")
	}
	if s.ads == nil {
		return Ad{}, ErrAdsUnavailable
	}
	prev := AdDraft
	row, press, actionID, err := s.beginPress(ctx, actor, in, AdPressCreatePaused, AdCreating,
		func(ctx context.Context, row *store.GtmAdSpec, item *store.GtmItem, _ *AdPress) error {
			prev = AdStatus(row.Status)
			if err := refuseUnfinished(item.ID, item.Title, item.EmailSubject, item.BodyMd, "create its ad"); err != nil {
				return err
			}
			if ItemStatus(item.Status) != ItemReview {
				return nil
			}
			// The press approves the ad's content: a person's act.
			expected := item.Revision
			item.Status = string(ItemApproved)
			if _, err := s.writeItem(ctx, actor.OrgID, item, expected); err != nil {
				return err
			}
			// The item's revision moved: the spec hash bound the one shown,
			// which the press was checked against above.
			return nil
		}, nil)
	if err != nil {
		return Ad{}, err
	}
	p, _ := AdPlatform(row.Platform).Spec()
	name := platformName(row)
	var results []string
	fail := func(status AdStatus, campaignID, msg string) (Ad, error) {
		if err := s.settle(ctx, actor, row, actionID, results, msg, func(r *store.GtmAdSpec) {
			r.Status, r.LastError = string(status), msg
			if campaignID != "" {
				r.PlatformCampaignID = campaignID
			}
		}); err != nil {
			return Ad{}, err
		}
		return Ad{}, adRefused(msg)
	}

	create := press.Calls[0]
	res, out := s.callAd(ctx, actor, row, create)
	results = append(results, res.Text)
	switch out.kind {
	case outcomeNotMade:
		return fail(prev, "", "The campaign was not created: "+out.msg)
	case outcomeRefused:
		return fail(prev, "", name+" refused the campaign: "+out.msg)
	case outcomeUnknown:
		return fail(AdFailed, "", name+" did not answer, so the campaign may or may not exist: check "+name+" and pause or delete it there before drafting the ad again.")
	}
	campaignID, ok := adspec.CampaignID(p, adspec.Result{Text: res.Text, Data: res.Data})
	if !ok {
		return fail(AdFailed, "", name+" created the campaign but its answer named no campaign id: find it in "+name+" and pause or delete it there.")
	}
	if row.BudgetAction != "" {
		action, args, ok := adspec.BudgetCall(p, row.AccountID, campaignID, rawArgs(row.BudgetArgs))
		if ok {
			bres, bout := s.callAd(ctx, actor, row, adCall(action, args))
			results = append(results, bres.Text)
			if bout.kind != outcomeOK {
				return fail(AdFailed, campaignID, "The campaign was created paused, but its budget was not set ("+firstNonEmptyStr(bout.msg, "no answer")+"): set it in "+name+", or pause it here.")
			}
		}
	}
	obs, rbText, rbErr := s.readBack(ctx, actor, row, campaignID)
	results = append(results, rbText)
	var note string
	switch {
	case rbErr != "":
		note = "Created paused; Reliant could not read it back (" + rbErr + "), so check it in " + name + "."
	case obs.Found && obs.Active:
		return fail(AdFailed, campaignID, name+" reports the new campaign as running, not paused: pause it now.")
	case obs.Found && overCaps(obs, row):
		return fail(AdFailed, campaignID, name+" reports a budget above the ad's caps: pause it, and fix the budget in "+name+".")
	case !obs.Found || !obs.Paused:
		note = "Created; Reliant could not confirm from " + name + "'s answer that it is paused, so check it there."
	}
	if err := s.settle(ctx, actor, row, actionID, results, "", func(r *store.GtmAdSpec) {
		r.Status, r.PlatformCampaignID, r.LastError = string(AdPaused), campaignID, note
	}); err != nil {
		return Ad{}, err
	}
	return s.loadAd(ctx, actor.OrgID, row.ID)
}

func firstNonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// overCaps reports whether a read-back's budget asks for more than the ad's
// caps.
func overCaps(obs adspec.Observed, row *store.GtmAdSpec) bool {
	return (obs.HasDaily && obs.DailyMinor > row.DailyCapMinor) || (obs.HasLifetime && obs.LifetimeMinor > row.LifetimeCapMinor)
}

// adRunsBound is the most an ad's earlier runs could have spent, from the
// budgets each Activate recorded as the platform reported them: a run's
// lifetime budget, or its daily budget for every day from the day it was
// pressed through the day it ended, no later than its end date. A run ends
// at the next pause the platform confirmed, or at the next Activate (whose
// read-back found it paused), or else today. Days count whole at both ends
// and an Activate the platform refused counts too, so a run is never
// undercounted.
func adRunsBound(actions []*store.GtmAdAction, today time.Time) int64 {
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	var total int64
	for i, a := range actions {
		if AdPressKind(a.Kind) != AdPressActivate {
			continue
		}
		start, end := day(a.DecidedAt.UTC()), day(today.UTC())
		for _, next := range actions[i+1:] {
			if AdPressKind(next.Kind) == AdPressActivate {
				end = day(next.DecidedAt.UTC())
				break
			}
			if AdPressKind(next.Kind) == AdPressPause && next.FinishedAt != nil && next.Error == "" {
				end = day(next.FinishedAt.UTC())
				break
			}
		}
		if a.EndsOn != nil && day(a.EndsOn.UTC()).Before(end) {
			end = day(a.EndsOn.UTC())
		}
		var run int64
		if days := int64(end.Sub(start)/(24*time.Hour)) + 1; days > 0 && a.DailyMinor > 0 {
			run = a.DailyMinor * days
		}
		if a.LifetimeMinor > 0 && (run == 0 || a.LifetimeMinor < run) {
			run = a.LifetimeMinor
		}
		total += run
	}
	return total
}

// readBack reads the campaign back; errText says why it could not.
func (s *service) readBack(ctx context.Context, actor Actor, row *store.GtmAdSpec, campaignID string) (adspec.Observed, string, string) {
	p, _ := AdPlatform(row.Platform).Spec()
	action, args := adspec.ReadBackCall(p, row.AccountID, campaignID)
	res, out := s.callAd(ctx, actor, row, adCall(action, args))
	if out.kind != outcomeOK {
		return adspec.Observed{}, res.Text, firstNonEmptyStr(out.msg, "no answer")
	}
	return adspec.ReadBack(p, campaignID, row.Currency, adspec.Result{Text: res.Text, Data: res.Data}), res.Text, ""
}

const adLifetimeSpent = "The ad's cumulative synced spend has reached its lifetime cap; it cannot be activated again."

// ActivateAd implements Service.
func (s *service) ActivateAd(ctx context.Context, actor Actor, in AdPressInput) (Ad, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Ad{}, err
	}
	if !actor.Person() {
		return Ad{}, personOnly("activate an ad")
	}
	if err := s.requireAdmin(ctx, actor, "activate an ad"); err != nil {
		return Ad{}, err
	}
	if s.ads == nil {
		return Ad{}, ErrAdsUnavailable
	}
	// Read the campaign back before holding the ad: a refusal here changes
	// nothing.
	current, err := s.store.GetAdSpec(ctx, actor.OrgID, in.AdID)
	if err != nil {
		return Ad{}, s.notFound(ctx, err, "ad", in.AdID)
	}
	if AdStatus(current.Status) != AdPaused {
		return Ad{}, ErrAdNoPress
	}
	p, _ := AdPlatform(current.Platform).Spec()
	if reason := adspec.ActivationBlock(p, current.EndsOn != nil); reason != "" {
		return Ad{}, adRefused(reason)
	}
	spend, err := s.store.AdSpendTotals(ctx, actor.OrgID, []string{current.ID}, time.Time{}, time.Time{})
	if err != nil {
		return Ad{}, err
	}
	if spend[current.ID].SpendMinor >= current.LifetimeCapMinor {
		return Ad{}, adRefused(adLifetimeSpent)
	}
	name := platformName(current)
	obs, _, rbErr := s.readBack(ctx, actor, current, current.PlatformCampaignID)
	switch {
	case rbErr != "":
		return Ad{}, adRefused("Reliant could not read the campaign back from " + name + " (" + rbErr + "), so it was not started.")
	case !obs.Found:
		return Ad{}, adRefused(name + "'s answer did not include the campaign, so it was not started: check it in " + name + ".")
	case !obs.Paused:
		return Ad{}, adRefused(name + " does not report the campaign as paused (" + firstNonEmptyStr(obs.RawStatus, "no status") + "), so it was not started.")
	case !obs.HasDaily && !obs.HasLifetime:
		return Ad{}, adRefused(name + "'s answer did not include the campaign's budget, so Reliant could not check it against the caps; it was not started.")
	case overCaps(obs, current):
		return Ad{}, adRefused(name + " reports a budget above the ad's caps, so it was not started: fix the budget in " + name + ".")
	}
	actions, err := s.store.ListAdActions(ctx, actor.OrgID, current.ID)
	if err != nil {
		return Ad{}, err
	}
	spent := max(spend[current.ID].SpendMinor, adRunsBound(actions, s.today()))
	if reason := adspec.ActivationBound(p, obs, s.today(), current.Currency, current.DailyCapMinor, current.LifetimeCapMinor, spent); reason != "" {
		return Ad{}, adRefused(name + "'s campaign was not started: " + reason + ".")
	}
	row, press, actionID, err := s.beginPress(ctx, actor, in, AdPressActivate, AdUpdating,
		func(ctx context.Context, row *store.GtmAdSpec, _ *store.GtmItem, _ *AdPress) error {
			if row.Revision != current.Revision {
				return ErrAdCardStale
			}
			spend, err := s.store.AdSpendTotals(ctx, actor.OrgID, []string{row.ID}, time.Time{}, time.Time{})
			if err != nil {
				return err
			}
			if spend[row.ID].SpendMinor >= row.LifetimeCapMinor {
				return adRefused(adLifetimeSpent)
			}
			// D5: the press approves one pause at the lifetime cap; its hash
			// binds that exact call.
			p, _ := AdPlatform(row.Platform).Spec()
			action, args := adspec.StatusCall(p, row.AccountID, row.PlatformCampaignID, false)
			row.AutoPauseHash = autoPauseHash(row, action, args)
			row.AutoPauseUsedAt = nil
			return nil
		}, &obs)
	if err != nil {
		return Ad{}, err
	}
	res, out := s.callAd(ctx, actor, row, press.Calls[0])
	results := []string{res.Text}
	switch out.kind {
	case outcomeOK:
		now := s.now()
		if err := s.settle(ctx, actor, row, actionID, results, "", func(r *store.GtmAdSpec) {
			r.Status, r.LastError, r.ActivatedBy, r.ActivatedAt = string(AdActive), "", actor.UserID, &now
		}); err != nil {
			return Ad{}, err
		}
		s.markAdItemPublished(ctx, actor, row.ItemID)
		return s.loadAd(ctx, actor.OrgID, row.ID)
	case outcomeUnknown:
		msg := name + " did not answer, so the campaign may be running: check it in " + name + ", or pause it here."
		if err := s.settle(ctx, actor, row, actionID, results, msg, func(r *store.GtmAdSpec) {
			r.Status, r.LastError = string(AdFailed), msg
		}); err != nil {
			return Ad{}, err
		}
		return Ad{}, adRefused(msg)
	}
	msg := "The campaign was not started: " + out.msg
	if out.kind == outcomeRefused {
		msg = name + " refused to start the campaign: " + out.msg
	}
	if err := s.settle(ctx, actor, row, actionID, results, msg, func(r *store.GtmAdSpec) {
		r.Status, r.LastError, r.AutoPauseHash = string(AdPaused), msg, ""
	}); err != nil {
		return Ad{}, err
	}
	return Ad{}, adRefused(msg)
}

// autoPauseHash binds the pause Activate pre-approves to its exact call on
// this ad's campaign: the sync runs a pause only when the call it would make
// hashes the same (the Activate press itself is in gtm_ad_actions).
func autoPauseHash(row *store.GtmAdSpec, action string, args map[string]any) string {
	return adHash("auto-pause", row.ID, row.AccountID, row.PlatformCampaignID, action, toolinput.ArgsHash(action, args))
}

// markAdItemPublished records the AD item PUBLISHED once its campaign runs;
// a failure is logged, never the press's.
func (s *service) markAdItemPublished(ctx context.Context, actor Actor, itemID string) {
	err := s.store.InTx(context.WithoutCancel(ctx), func(ctx context.Context) error {
		item, err := s.store.GetItem(ctx, actor.OrgID, itemID)
		if err != nil {
			return err
		}
		if st := ItemStatus(item.Status); st != ItemApproved && st != ItemScheduled {
			return nil
		}
		expected := item.Revision
		item.Status = string(ItemPublished)
		_, err = s.writeItem(ctx, actor.OrgID, item, expected)
		return err
	})
	if err != nil {
		s.log.WarnContext(ctx, "gtm: an activated ad's item was not marked published", "item_id", itemID, "error", err)
	}
}

// PauseAd implements Service.
func (s *service) PauseAd(ctx context.Context, actor Actor, in AdPressInput) (Ad, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Ad{}, err
	}
	if !actor.Person() {
		return Ad{}, personOnly("pause an ad")
	}
	if s.ads == nil {
		return Ad{}, ErrAdsUnavailable
	}
	var prev AdStatus
	row, press, actionID, err := s.beginPress(ctx, actor, in, AdPressPause, AdUpdating,
		func(_ context.Context, row *store.GtmAdSpec, _ *store.GtmItem, _ *AdPress) error {
			prev = AdStatus(row.Status)
			return nil
		}, nil)
	if err != nil {
		return Ad{}, err
	}
	if err := s.pauseCampaign(ctx, actor, row, actionID, press.Calls[0], prev); err != nil {
		return Ad{}, err
	}
	return s.loadAd(ctx, actor.OrgID, row.ID)
}

// pauseCampaign makes a pause call for a held ad and settles it: PAUSED
// (ENDED past its end date) when it went through, prev with the reason
// when it did not.
func (s *service) pauseCampaign(ctx context.Context, actor Actor, row *store.GtmAdSpec, actionID string, c AdCall, prev AdStatus) error {
	name := platformName(row)
	res, out := s.callAd(ctx, actor, row, c)
	results := []string{res.Text}
	if out.kind == outcomeOK {
		status := AdPaused
		if row.EndsOn != nil && s.today().After(*row.EndsOn) {
			status = AdEnded
		}
		return s.settle(ctx, actor, row, actionID, results, "", func(r *store.GtmAdSpec) {
			r.Status, r.LastError, r.AutoPauseHash = string(status), "", ""
		})
	}
	msg := "The campaign was not paused: " + firstNonEmptyStr(out.msg, "no answer")
	switch out.kind {
	case outcomeRefused:
		msg = name + " refused to pause the campaign: " + out.msg
	case outcomeUnknown:
		msg = name + " did not answer, so the campaign may still be running: check it in " + name + "."
		prev = AdFailed
	}
	if err := s.settle(ctx, actor, row, actionID, results, msg, func(r *store.GtmAdSpec) {
		r.Status, r.LastError = string(prev), msg
	}); err != nil {
		return err
	}
	return adRefused(msg)
}
