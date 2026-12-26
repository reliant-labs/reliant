// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// fakeStore is an in-memory Store with the real one's org scoping and
// revision checks, so the service's rules can be exercised end to end
// without a database. InTx runs fn once and never rolls back.
type fakeStore struct {
	campaigns   map[string]*store.GtmCampaign
	items       map[string]*store.GtmItem
	positioning map[string]*store.GtmPositioning
	claims      map[string]*store.GtmClaim
	// revisions are gtm_positioning_revisions, by org then revision.
	revisions map[string]map[int32]*store.GtmPositioningRevision
	// firstParty are gtm_first_party_sources, by org.
	firstParty map[string]*store.GtmFirstPartySource
	seq        int
	// r2s holds the r2/r3 tables (fake_store_r2_test.go).
	r2s *fakeR2
	// auto holds the auto-approve tables (fake_store_auto_test.go).
	auto *fakeAuto
	// wfs holds the linked-workflow tables (fake_store_workflows_test.go).
	wfs *fakeWorkflows
	// stepsS holds the campaign steps tables (fake_store_steps_test.go).
	stepsS *fakeSteps
	// pros holds the prospects tables (fake_store_prospects_test.go).
	pros *fakeProspects
	// voiceS holds the voice tables (fake_store_voice_test.go).
	voiceS *fakeVoice
	// threadsS holds gtm_email_messages (fake_store_threads_test.go).
	threadsS *fakeThreads
	// feedback are gtm_draft_feedback rows (fake_store_feedback_test.go).
	feedback []*store.GtmDraftFeedback
	// crmS holds the CRM sync tables (fake_store_crm_test.go).
	crmS *fakeCRM
	// pubs are gtm_publications, by id (fake_store_publications_test.go).
	pubs map[string]*store.GtmPublication
	// eventsS holds the event tables (fake_store_events_test.go).
	eventsS *fakeEvents
	// blogs are gtm_blogs, by org (fake_store_blog_test.go).
	blogs         map[string]*store.GtmBlog
	blogSnapshots map[string]BlogPost
	// adsS holds the ads tables (fake_store_ads_test.go).
	adsS *fakeAds
	// signalsS holds the signal tables (fake_store_signals_test.go).
	signalsS *fakeSignals
	// metrics are gtm_metric_snapshots, by id (fake_store_metrics_test.go).
	metrics map[string]*store.GtmMetricSnapshot
	// utmKeyRows are gtm_campaign_utm_keys, by (org, key)
	// (fake_store_links_test.go).
	utmKeyRows map[[2]string]*store.GtmCampaignUtmKey
	// work are gtm_work_attempts, by key (fake_store_work_test.go).
	work map[[4]string]*store.GtmWorkAttempt
	// arrivals are gtm_review_arrivals, by (org, item, reviewer).
	arrivals map[[3]string]arrival
	// failUpdateItem, when set, is returned by the next UpdateItem.
	failUpdateItem error
	// failRelease, when set, is returned by the next ReleaseItemSend.
	failRelease error
	// failRecordSentFrom, when set, is every RecordSentFrom's error.
	failRecordSentFrom error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		campaigns:   map[string]*store.GtmCampaign{},
		items:       map[string]*store.GtmItem{},
		positioning: map[string]*store.GtmPositioning{},
		claims:      map[string]*store.GtmClaim{},
		auto:        newFakeAuto(),
		revisions:   map[string]map[int32]*store.GtmPositioningRevision{},
		firstParty:  map[string]*store.GtmFirstPartySource{},
	}
}

var _ Store = (*fakeStore)(nil)

func (f *fakeStore) nextID() string {
	f.seq++
	return fmt.Sprintf("id-%03d", f.seq)
}

// InTx refuses a done ctx, as a real transaction cannot begin on one.
func (f *fakeStore) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(ctx)
}

func sortedPage[T any](m map[string]*T, keep func(*T) bool, id func(*T) string, limit, offset int) []*T {
	var out []*T
	for _, v := range m {
		if keep(v) {
			c := *v
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return id(out[i]) < id(out[j]) })
	if offset > len(out) {
		return nil
	}
	out = out[offset:]
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func linkMatches(want *string, got *string) bool {
	switch {
	case want == nil:
		return true
	case *want == "":
		return got == nil
	}
	return got != nil && *got == *want
}

func (f *fakeStore) ListCampaigns(_ context.Context, flt CampaignFilter) ([]*store.GtmCampaign, error) {
	return sortedPage(f.campaigns, func(r *store.GtmCampaign) bool {
		return r.OrgID == flt.OrgID && (flt.Status == "" || r.Status == string(flt.Status)) &&
			(flt.StrategyID == "" || (r.StrategyID != nil && *r.StrategyID == flt.StrategyID))
	}, func(r *store.GtmCampaign) string { return r.ID }, flt.Limit, flt.Offset), nil
}

func (f *fakeStore) GetCampaign(_ context.Context, orgID, id string) (*store.GtmCampaign, error) {
	r, ok := f.campaigns[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CreateCampaign(_ context.Context, row *store.GtmCampaign) error {
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.campaigns[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateCampaign(_ context.Context, row *store.GtmCampaign, expected int32) error {
	cur, ok := f.campaigns[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	f.campaigns[row.ID] = &c
	return nil
}

func (f *fakeStore) ListItems(_ context.Context, flt ItemFilter) ([]*store.GtmItem, error) {
	return sortedPage(f.items, func(r *store.GtmItem) bool {
		if r.OrgID != flt.OrgID || !linkMatches(flt.CampaignID, r.CampaignID) {
			return false
		}
		if !linkMatches(flt.ChannelID, r.ChannelID) || !linkMatches(flt.ContactID, r.ContactID) {
			return false
		}
		if (flt.Format != "" && r.Format != string(flt.Format)) || (flt.Status != "" && r.Status != string(flt.Status)) {
			return false
		}
		if flt.ScheduledFrom != nil && (r.ScheduledAt == nil || r.ScheduledAt.Before(*flt.ScheduledFrom)) {
			return false
		}
		if flt.ScheduledTo != nil && (r.ScheduledAt == nil || !r.ScheduledAt.Before(*flt.ScheduledTo)) {
			return false
		}
		if flt.FollowUpOf != nil && deref(r.FollowUpOfItemID) != *flt.FollowUpOf {
			return false
		}
		if flt.DueBefore != nil && (r.FollowUpOfItemID == nil || r.ScheduledAt == nil || !r.ScheduledAt.Before(*flt.DueBefore) || !pendingFollowUp(r)) {
			return false
		}
		if flt.NeedsResponse != nil && r.NeedsResponse != *flt.NeedsResponse {
			return false
		}
		if flt.GmailThreadID != "" && r.GmailThreadID != flt.GmailThreadID {
			return false
		}
		if flt.HeldBefore != nil && !heldSince(r, *flt.HeldBefore) {
			return false
		}
		if r.ReviewerUserID != nil && slices.Contains(flt.NotReviewers, *r.ReviewerUserID) {
			return false
		}
		return linkMatches(flt.EventID, r.EventID)
	}, func(r *store.GtmItem) string { return r.ID }, flt.Limit, flt.Offset), nil
}

func (f *fakeStore) ListReviewers(_ context.Context, orgID string) ([]string, error) {
	var ids []string
	for _, r := range f.items {
		if r.OrgID == orgID && r.ReviewerUserID != nil && !slices.Contains(ids, *r.ReviewerUserID) {
			ids = append(ids, *r.ReviewerUserID)
		}
	}
	return ids, nil
}

func heldSince(r *store.GtmItem, at time.Time) bool {
	return r.Status == string(ItemApproved) && r.ApprovalHash != "" && !r.UpdatedAt.After(at)
}

func (f *fakeStore) CountAttention(ctx context.Context, orgID string, heldBefore time.Time, notReviewers []string) (Attention, error) {
	var a Attention
	for _, r := range f.items {
		switch {
		case r.OrgID != orgID:
		case r.ReviewerUserID != nil && slices.Contains(notReviewers, *r.ReviewerUserID):
		case r.Status == string(ItemReview):
			a.InReview++
		case r.Status == string(ItemSent) && r.NeedsResponse:
			a.NeedsResponse++
		case heldSince(r, heldBefore):
			a.SendsInDoubt++
		}
	}
	proposed, err := f.ListStrategies(ctx, StrategyFilter{OrgID: orgID, Status: StrategyProposed})
	if err != nil {
		return Attention{}, err
	}
	signals, err := f.CountSignals(ctx, orgID, SignalNew)
	a.ProposedStrategies, a.NewSignals = len(proposed), int(signals)
	return a, err
}

// arrival is a gtm_review_arrivals row.
type arrival struct {
	at    time.Time
	taken bool
}

func (f *fakeStore) ReviewQueues(_ context.Context, orgID string, now time.Time, doubtAfter time.Duration) (map[string]ReviewQueue, error) {
	out := map[string]ReviewQueue{}
	for _, r := range f.items {
		q := ReviewQueue{Count: 1}
		switch {
		case r.OrgID != orgID:
			continue
		case r.Status == string(ItemReview):
			if _, noted := f.arrivals[[3]string{orgID, r.ID, deref(r.ReviewerUserID)}]; !noted {
				q.Newest = r.CreatedAt
			}
		case heldSince(r, now.Add(-doubtAfter)):
			q.Newest = r.UpdatedAt.Add(doubtAfter)
		default:
			continue
		}
		out[deref(r.ReviewerUserID)] = out[deref(r.ReviewerUserID)].add(q)
	}
	for k, a := range f.arrivals {
		q := ReviewQueue{Newest: a.at}
		if a.taken {
			q = ReviewQueue{taken: a.at}
		}
		if k[0] == orgID {
			out[k[2]] = out[k[2]].add(q)
		}
	}
	return out, nil
}

func (f *fakeStore) RecordArrival(_ context.Context, orgID, itemID, reviewer string, at time.Time) error {
	k := [3]string{orgID, itemID, reviewer}
	if at.After(f.arrivals[k].at) {
		f.setArrival(k, arrival{at: at})
	}
	return nil
}

func (f *fakeStore) RecordTakeover(_ context.Context, orgID, itemID, reviewer string, at time.Time) error {
	k := [3]string{orgID, itemID, reviewer}
	if _, noted := f.arrivals[k]; !noted {
		f.setArrival(k, arrival{at: at, taken: true})
	}
	return nil
}

func (f *fakeStore) setArrival(k [3]string, a arrival) {
	if f.arrivals == nil {
		f.arrivals = map[[3]string]arrival{}
	}
	f.arrivals[k] = a
}

func (f *fakeStore) GetItem(_ context.Context, orgID, id string) (*store.GtmItem, error) {
	r, ok := f.items[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	c.EmailTo = slices.Clone(r.EmailTo)
	return &c, nil
}

func (f *fakeStore) HoldItemSend(_ context.Context, orgID, id string, revision int32, hash string, at time.Time) error {
	r, ok := f.items[id]
	if !ok || r.OrgID != orgID || r.Revision != revision || r.Status != string(ItemApproved) || r.ApprovalHash != "" {
		return ErrRevisionConflict
	}
	r.ApprovalHash, r.UpdatedAt = hash, at
	return nil
}

func (f *fakeStore) ReleaseItemSend(_ context.Context, orgID, id string, revision int32, hash string, at time.Time, invalidate bool, status ItemStatus) error {
	if err := f.failRelease; err != nil {
		f.failRelease = nil
		return err
	}
	r, ok := f.items[id]
	if !ok || r.OrgID != orgID || r.Revision != revision || r.Status != string(ItemApproved) || r.ApprovalHash != hash {
		return ErrRevisionConflict
	}
	r.ApprovalHash, r.UpdatedAt, r.Status = "", at, string(status)
	if invalidate {
		r.Revision++
	}
	return nil
}

func (f *fakeStore) CreateItem(ctx context.Context, row *store.GtmItem) error {
	if row.IdempotencyKey != "" {
		if _, err := f.FindItemByIdempotencyKey(ctx, row.OrgID, row.IdempotencyKey); err == nil {
			return fmt.Errorf("create gtm item: idempotency key %q taken", row.IdempotencyKey)
		}
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.items[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateItem(_ context.Context, row *store.GtmItem, expected int32) error {
	if err := f.failUpdateItem; err != nil {
		f.failUpdateItem = nil
		return err
	}
	cur, ok := f.items[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	f.items[row.ID] = &c
	return nil
}

func (f *fakeStore) GetPositioning(_ context.Context, orgID string) (*store.GtmPositioning, error) {
	r, ok := f.positioning[orgID]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CreatePositioning(_ context.Context, row *store.GtmPositioning) error {
	if _, ok := f.positioning[row.OrgID]; ok {
		return ErrRevisionConflict
	}
	c := *row
	f.positioning[row.OrgID] = &c
	return nil
}

func (f *fakeStore) UpdatePositioning(_ context.Context, row *store.GtmPositioning, expected int32) error {
	cur, ok := f.positioning[row.OrgID]
	if !ok || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	f.positioning[row.OrgID] = &c
	return nil
}

func (f *fakeStore) CreatePositioningRevision(_ context.Context, row *store.GtmPositioningRevision) error {
	org := f.revisions[row.OrgID]
	if org == nil {
		org = map[int32]*store.GtmPositioningRevision{}
		f.revisions[row.OrgID] = org
	}
	if _, ok := org[row.Revision]; ok {
		return ErrRevisionConflict
	}
	c := *row
	f.seq++
	c.ID = fmt.Sprintf("rev-%d", f.seq)
	org[row.Revision] = &c
	return nil
}

func (f *fakeStore) ListPositioningRevisions(_ context.Context, orgID string, limit, offset int) ([]*store.GtmPositioningRevision, error) {
	var out []*store.GtmPositioningRevision
	for _, r := range f.revisions[orgID] {
		c := *r
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Revision > out[j].Revision })
	if offset >= len(out) {
		return nil, nil
	}
	out = out[offset:]
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) GetPositioningRevision(_ context.Context, orgID string, revision int32) (*store.GtmPositioningRevision, error) {
	r, ok := f.revisions[orgID][revision]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) PrunePositioningRevisions(_ context.Context, orgID string, keep int) error {
	org := f.revisions[orgID]
	var latest int32
	targets := map[int32]bool{}
	for rev, r := range org {
		latest = max(latest, rev)
		if r.RestoredFromRevision != nil {
			targets[*r.RestoredFromRevision] = true
		}
	}
	for rev := range org {
		if rev <= latest-int32(keep) && !targets[rev] {
			delete(org, rev)
		}
	}
	return nil
}

func (f *fakeStore) GetFirstPartySources(_ context.Context, orgID string) (*store.GtmFirstPartySource, error) {
	r, ok := f.firstParty[orgID]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CreateFirstPartySources(_ context.Context, row *store.GtmFirstPartySource) error {
	if _, ok := f.firstParty[row.OrgID]; ok {
		return ErrRevisionConflict
	}
	c := *row
	f.firstParty[row.OrgID] = &c
	return nil
}

func (f *fakeStore) UpdateFirstPartySources(_ context.Context, row *store.GtmFirstPartySource, expected int32) error {
	cur, ok := f.firstParty[row.OrgID]
	if !ok || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	f.firstParty[row.OrgID] = &c
	return nil
}

func (f *fakeStore) ListClaims(_ context.Context, flt ClaimFilter) ([]*store.GtmClaim, error) {
	return sortedPage(f.claims, func(r *store.GtmClaim) bool {
		return r.OrgID == flt.OrgID && (flt.Status == "" || r.Status == string(flt.Status)) &&
			(flt.Category == "" || r.Category == string(flt.Category))
	}, func(r *store.GtmClaim) string { return r.ID }, flt.Limit, flt.Offset), nil
}

func (f *fakeStore) GetClaim(_ context.Context, orgID, id string) (*store.GtmClaim, error) {
	r, ok := f.claims[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CreateClaim(_ context.Context, row *store.GtmClaim) error {
	for _, c := range f.claims {
		if c.OrgID == row.OrgID && c.Text == row.Text {
			return ErrClaimExists
		}
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.claims[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateClaim(_ context.Context, row *store.GtmClaim, expected int32) error {
	cur, ok := f.claims[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Text, c.Category = cur.Text, cur.Category
	c.Revision = expected + 1
	f.claims[row.ID] = &c
	return nil
}
