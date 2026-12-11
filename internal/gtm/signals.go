// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

// Signals (research/gtm/phase4/design-signal-inbox.md): the org's monitors,
// and the matches its watchers and its people store.
//
// Nothing here posts. A person replies by hand, wherever the thread is, and
// records it (REPLIED, with the URL of their reply) or dismisses it. An
// agent:
//   - creates PAUSED monitors, and edits only PAUSED monitors an agent
//     created; a person makes a monitor ACTIVE (it is what a watcher
//     fetches: an egress decision) and deletes one;
//   - saves ranked matches (SaveSignals) and pastes a thread
//     (CreateSignal);
//   - links a signal to a contact or an item, and never moves its status:
//     REPLIED and DISMISSED record a person's act.
//
// The unique (org, source, external id) index is the seen-state: every
// ranked match is stored, those under the monitor's minimum score as
// BELOW_THRESHOLD with only their id, URL and score, so the scorer never
// ranks the same thing twice and a retried save is a no-op. A Hacker News
// draft is always talking points (its guidelines ask for no generated
// text).

var (
	signalSources       = []SignalSource{SignalSourceHN, SignalSourceLobsters, SignalSourceStackExchange, SignalSourceEmailAlert, SignalSourceManual, SignalSourceProduct, SignalSourceIntegration}
	signalSavedSources  = []SignalSource{SignalSourceHN, SignalSourceLobsters, SignalSourceStackExchange, SignalSourceEmailAlert, SignalSourceProduct, SignalSourceIntegration}
	signalStatuses      = []SignalStatus{SignalNew, SignalReplied, SignalDismissed, SignalBelowThreshold}
	signalDecidable     = []SignalStatus{SignalNew, SignalReplied, SignalDismissed}
	signalDraftKinds    = []SignalDraftKind{SignalDraftReply, SignalDraftTalkingPoints}
	signalMonitorStatus = []SignalMonitorStatus{SignalMonitorActive, SignalMonitorPaused}
	// signalQueryKeys are the sources a watcher searches. Stack Exchange is
	// a stored source but not searched yet: without an API key every
	// request from the platform's egress shares one 300-a-day IP quota.
	signalQueryKeys      = []string{SignalQueryHN, SignalQueryLobsters}
	signalExternalIDForm = regexp.MustCompile(`^[A-Za-z0-9:_.-]{1,200}$`)
	// signalTagForm is a Lobsters or Stack Exchange tag.
	signalTagForm = regexp.MustCompile(`^[a-z0-9][a-z0-9.+#-]{0,34}$`)
)

// --- monitors ---

// ListSignalMonitors lists the org's monitors, oldest first.
func (s *service) ListSignalMonitors(ctx context.Context, actor Actor, in ListSignalMonitorsInput) ([]SignalMonitor, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	for _, st := range in.Statuses {
		if !slices.Contains(signalMonitorStatus, st) {
			return nil, invalid("statuses", "unknown status")
		}
	}
	rows, err := s.store.ListSignalMonitors(ctx, actor.OrgID, in.Statuses)
	if err != nil {
		return nil, err
	}
	out := make([]SignalMonitor, 0, len(rows))
	for _, r := range rows {
		out = append(out, signalMonitorFromRow(r))
	}
	return out, nil
}

// checkSignalMonitorFields is a monitor's field rule, normalizing in: the
// name trimmed, queries trimmed with empty ones and empty sources dropped,
// exclusions trimmed and deduped.
func checkSignalMonitorFields(in *UpsertSignalMonitorInput) error {
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	if in.MinScore == nil {
		in.MinScore = ptr(float64(DefaultSignalMinScore))
	}
	checks := []error{
		checkLen("name", in.Name, 1, maxSignalMonitorName),
		checkLen("brief_md", in.BriefMD, 0, maxSignalBrief),
	}
	if m := *in.MinScore; math.IsNaN(m) || m < 0 || m > 1 {
		checks = append(checks, invalid("min_score", "0 to 1"))
	}
	queries := map[string][]string{}
	for key, list := range in.Queries {
		if !slices.Contains(signalQueryKeys, key) {
			checks = append(checks, invalid("queries", fmt.Sprintf("unknown source %q (one of %s)", key, strings.Join(signalQueryKeys, ", "))))
			continue
		}
		var kept []string
		for _, q := range list {
			q = strings.TrimSpace(q)
			if q == "" || slices.Contains(kept, q) {
				continue
			}
			if key != SignalQueryHN {
				q = strings.ToLower(q)
				if !signalTagForm.MatchString(q) {
					checks = append(checks, invalid("queries."+key, fmt.Sprintf("%q is not a tag", q)))
					continue
				}
			}
			kept = append(kept, q)
		}
		switch {
		case len(kept) > maxSignalQueries:
			checks = append(checks, invalid("queries."+key, fmt.Sprintf("at most %d", maxSignalQueries)))
		case len(kept) > 0:
			for _, q := range kept {
				checks = append(checks, checkLen("queries."+key, q, 0, maxSignalQueryLen))
			}
			queries[key] = kept
		}
	}
	in.Queries = queries
	var terms []string
	for _, t := range in.ExcludeTerms {
		t = strings.TrimSpace(t)
		if t != "" && !slices.Contains(terms, t) {
			checks = append(checks, checkLen("exclude_terms", t, 0, maxSignalExcludeTerm))
			terms = append(terms, t)
		}
	}
	if len(terms) > maxSignalExcludeTerms {
		checks = append(checks, invalid("exclude_terms", fmt.Sprintf("at most %d", maxSignalExcludeTerms)))
	}
	in.ExcludeTerms = terms
	return firstErr(checks...)
}

// UpsertSignalMonitor creates a monitor or replaces one at the revision
// read.
func (s *service) UpsertSignalMonitor(ctx context.Context, actor Actor, in UpsertSignalMonitorInput) (SignalMonitor, error) {
	if err := s.admit(ctx, actor); err != nil {
		return SignalMonitor{}, err
	}
	if in.Status != "" && !slices.Contains(signalMonitorStatus, in.Status) {
		return SignalMonitor{}, invalid("status", "unknown status")
	}
	if in.Status == SignalMonitorActive && !actor.Person() {
		return SignalMonitor{}, personOnly("turn a signal monitor on")
	}
	if err := checkSignalMonitorFields(&in); err != nil {
		return SignalMonitor{}, err
	}
	queries, err := json.Marshal(in.Queries)
	if err != nil {
		return SignalMonitor{}, fmt.Errorf("encode signal monitor queries: %w", err)
	}
	var out SignalMonitor
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		if err := s.checkCampaignLink(ctx, actor.OrgID, in.CampaignID); err != nil {
			return err
		}
		now, by := s.now(), string(actor.writtenBy())
		var row *store.GtmSignalMonitor
		if in.ID == "" {
			if in.ExpectedRevision != 0 {
				return invalid("expected_revision", "0 creates a monitor")
			}
			n, err := s.store.CountSignalMonitors(ctx, actor.OrgID)
			if err != nil {
				return err
			}
			if n >= MaxSignalMonitors {
				return invalid("monitors", fmt.Sprintf("an org has at most %d signal monitors", MaxSignalMonitors))
			}
			row = &store.GtmSignalMonitor{
				ID: ulid.Make().String(), OrgID: actor.OrgID, Status: string(SignalMonitorPaused),
				CreatedBy: actor.UserID, CreatedByKind: by, Revision: 1, CreatedAt: now,
			}
		} else {
			if err := checkRevision(in.ExpectedRevision); err != nil {
				return err
			}
			cur, err := s.store.GetSignalMonitor(ctx, actor.OrgID, in.ID)
			if err != nil {
				return s.notFound(ctx, err, "signal monitor", in.ID)
			}
			if cur.Revision != in.ExpectedRevision {
				return conflict(in.ID, in.ExpectedRevision, cur.Revision)
			}
			if !actor.Person() && (cur.Status != string(SignalMonitorPaused) || cur.CreatedByKind != string(WrittenByAgent)) {
				return personOnly("change a signal monitor that is on, or that a person made")
			}
			row = cur
		}
		row.Name, row.BriefMd, row.Queries, row.ExcludeTerms = in.Name, in.BriefMD, queries, in.ExcludeTerms
		row.MinScore, row.CampaignID = in.MinScore, strPtrOrNil(in.CampaignID)
		if in.Status != "" {
			row.Status = string(in.Status)
		}
		row.UpdatedBy, row.UpdatedByKind, row.UpdatedAt = actor.UserID, by, now
		if in.ID == "" {
			if err := s.store.CreateSignalMonitor(ctx, row); err != nil {
				return err
			}
		} else if err := s.store.UpdateSignalMonitor(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, row.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetSignalMonitor(ctx, actor.OrgID, row.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetSignalMonitor(ctx, actor.OrgID, row.ID)
		if err != nil {
			return err
		}
		out = signalMonitorFromRow(stored)
		return nil
	})
	return out, err
}

// DeleteSignalMonitor deletes a monitor; its signals stay, unlinked. A
// person's.
func (s *service) DeleteSignalMonitor(ctx context.Context, actor Actor, id string) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	if !actor.Person() {
		return personOnly("delete a signal monitor")
	}
	if err := checkID("id", id); err != nil {
		return err
	}
	return s.notFound(ctx, s.store.DeleteSignalMonitor(ctx, actor.OrgID, id), "signal monitor", id)
}

// --- signals ---

// ListSignals lists the org's signals, best score first, then newest.
func (s *service) ListSignals(ctx context.Context, actor Actor, in ListSignalsInput) (ListSignalsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListSignalsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultSignalPageSize, MaxSignalPageSize)
	if err != nil {
		return ListSignalsResult{}, err
	}
	statuses := in.Statuses
	if len(statuses) == 0 {
		statuses = signalDecidable
	}
	for _, st := range statuses {
		if !slices.Contains(signalStatuses, st) {
			return ListSignalsResult{}, invalid("statuses", "unknown status")
		}
	}
	for _, src := range in.Sources {
		if !slices.Contains(signalSources, src) {
			return ListSignalsResult{}, invalid("sources", "unknown source")
		}
	}
	if in.MinScore != nil && (math.IsNaN(*in.MinScore) || *in.MinScore < 0 || *in.MinScore > 1) {
		return ListSignalsResult{}, invalid("min_score", "0 to 1")
	}
	rows, err := s.store.ListSignals(ctx, SignalFilter{
		OrgID: actor.OrgID, Statuses: statuses, Sources: in.Sources, MonitorID: in.MonitorID,
		MinScore: in.MinScore, Since: utcPtr(in.Since), Undigested: in.Undigested, Limit: limit, Offset: offset,
	})
	if err != nil {
		return ListSignalsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	count, err := s.store.CountSignals(ctx, actor.OrgID, SignalNew)
	if err != nil {
		return ListSignalsResult{}, err
	}
	out := ListSignalsResult{Signals: make([]Signal, 0, len(rows)), NextPageToken: next, NewCount: count}
	for _, r := range rows {
		out.Signals = append(out.Signals, signalFromRow(r))
	}
	return out, nil
}

// GetSignal returns one signal.
func (s *service) GetSignal(ctx context.Context, actor Actor, id string) (Signal, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Signal{}, err
	}
	if err := checkID("id", id); err != nil {
		return Signal{}, err
	}
	row, err := s.store.GetSignal(ctx, actor.OrgID, id)
	if err != nil {
		return Signal{}, s.notFound(ctx, err, "signal", id)
	}
	return signalFromRow(row), nil
}

// UpdateSignal records a person's decision on a signal (REPLIED with the
// URL of their reply, DISMISSED with a reason, NEW to reopen it) and sets
// its links. An agent sets only the links.
func (s *service) UpdateSignal(ctx context.Context, actor Actor, in UpdateSignalInput) (Signal, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Signal{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision),
		checkLen("dismiss_reason", in.DismissReason, 0, maxSignalDismissReason)); err != nil {
		return Signal{}, err
	}
	in.RepliedURL = strings.TrimSpace(in.RepliedURL)
	switch {
	case in.Status == "" && (in.RepliedURL != "" || in.DismissReason != ""):
		return Signal{}, invalid("status", "a reply URL or a dismiss reason comes with its status")
	case in.Status == "":
	case !actor.Person():
		return Signal{}, personOnly("mark a signal replied, dismissed or new")
	case !slices.Contains(signalDecidable, in.Status):
		return Signal{}, invalid("status", "NEW, REPLIED or DISMISSED")
	case in.Status == SignalReplied && in.RepliedURL == "":
		return Signal{}, invalid("replied_url", "the URL of the reply you posted")
	case in.Status == SignalReplied:
		if err := checkHTTPSURL("replied_url", in.RepliedURL); err != nil {
			return Signal{}, err
		}
	case in.RepliedURL != "":
		return Signal{}, invalid("replied_url", "only a REPLIED signal has one")
	case in.Status != SignalDismissed && in.DismissReason != "":
		return Signal{}, invalid("dismiss_reason", "only a DISMISSED signal has one")
	}
	var out Signal
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetSignal(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "signal", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		if in.ContactID != nil {
			if err := s.checkContactLink(ctx, actor.OrgID, *in.ContactID); err != nil {
				return err
			}
			row.ContactID = strPtrOrNil(*in.ContactID)
		}
		if in.ItemID != nil {
			if err := s.checkItemLink(ctx, actor.OrgID, *in.ItemID); err != nil {
				return err
			}
			row.ItemID = strPtrOrNil(*in.ItemID)
		}
		now := s.now()
		if in.Status != "" {
			row.Status, row.RepliedURL, row.DismissReason = string(in.Status), strPtrOrNil(in.RepliedURL), in.DismissReason
			if in.Status == SignalNew {
				row.DecidedBy, row.DecidedAt = "", nil
			} else {
				row.DecidedBy, row.DecidedAt = actor.UserID, &now
			}
		}
		row.UpdatedAt = now
		if err := s.store.UpdateSignal(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, row.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetSignal(ctx, actor.OrgID, row.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetSignal(ctx, actor.OrgID, row.ID)
		if err != nil {
			return err
		}
		out = signalFromRow(stored)
		return nil
	})
	return out, err
}

// checkContactLink is rule 2 for a link: id is "" or a contact of the org.
func (s *service) checkContactLink(ctx context.Context, orgID, id string) error {
	if id == "" {
		return nil
	}
	if _, err := s.store.GetContact(ctx, orgID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "contact_id", ID: id}
		}
		return err
	}
	return nil
}

// checkItemLink is rule 2 for a link: id is "" or an item of the org.
func (s *service) checkItemLink(ctx context.Context, orgID, id string) error {
	if id == "" {
		return nil
	}
	if _, err := s.store.GetItem(ctx, orgID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "item_id", ID: id}
		}
		return err
	}
	return nil
}

// checkHTTPSURL is an https URL of at most MaxURLLen characters.
func checkHTTPSURL(field, v string) error {
	if err := checkURL(field, v); err != nil {
		return err
	}
	if !strings.HasPrefix(v, "https://") {
		return invalid(field, "an https URL")
	}
	return nil
}

// manualSignalID is a pasted URL's external id: its SHA-256, so pasting a
// thread twice finds the first.
func manualSignalID(u string) string {
	sum := sha256.Sum256([]byte(u))
	return "manual:" + hex.EncodeToString(sum[:])[:40]
}

// CreateSignal stores a thread a person (or a chat) pasted, as a NEW MANUAL
// signal; one the org already has for that URL comes back unchanged.
func (s *service) CreateSignal(ctx context.Context, actor Actor, in CreateSignalInput) (CreateSignalResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CreateSignalResult{}, err
	}
	in.URL = strings.TrimSpace(in.URL)
	if in.URL == "" {
		return CreateSignalResult{}, invalid("url", "required")
	}
	if err := checkHTTPSURL("url", in.URL); err != nil {
		return CreateSignalResult{}, err
	}
	if err := firstErr(
		checkLen("title", in.Title, 0, maxSignalTitle),
		checkLen("where_label", in.WhereLabel, 0, maxSignalWhere),
		checkLen("author", in.Author, 0, maxSignalAuthor),
		checkLen("excerpt", in.Excerpt, 0, maxSignalExcerpt),
		checkLen("kind", in.Kind, 0, maxSignalKind),
	); err != nil {
		return CreateSignalResult{}, err
	}
	now := s.now()
	if _, err := s.store.SweepSignals(ctx, actor.OrgID, now); err != nil {
		return CreateSignalResult{}, err
	}
	extID := manualSignalID(in.URL)
	row := &store.GtmSignal{
		ID: ulid.Make().String(), OrgID: actor.OrgID, Source: string(SignalSourceManual), ExternalID: extID,
		URL: in.URL, Kind: signalText(in.Kind, maxSignalKind), WhereLabel: signalText(in.WhereLabel, maxSignalWhere),
		Author: signalText(in.Author, maxSignalAuthor), Title: signalText(in.Title, maxSignalTitle),
		Excerpt: signalText(in.Excerpt, maxSignalExcerpt), PostedAt: utcPtr(in.PostedAt),
		DraftKind: string(SignalDraftReply), Status: string(SignalNew),
		CreatedBy: actor.UserID, CreatedByKind: string(actor.writtenBy()), Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	ids, err := s.store.InsertSignals(ctx, []*store.GtmSignal{row})
	if err != nil {
		return CreateSignalResult{}, err
	}
	created := len(ids) == 1
	stored, err := s.store.FindSignal(ctx, actor.OrgID, SignalSourceManual, extID)
	if err != nil {
		return CreateSignalResult{}, err
	}
	return CreateSignalResult{Signal: signalFromRow(stored), Created: created}, nil
}

// FilterNewSignals returns the ids among in's the org has not stored from
// its source (in their order, once each): what a watcher still has to rank.
// An id that could never be stored (not of the external id form) is
// dropped. No text goes in or comes out.
func (s *service) FilterNewSignals(ctx context.Context, actor Actor, in FilterNewSignalsInput) ([]string, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if !slices.Contains(signalSources, in.Source) {
		return nil, invalid("source", "unknown source")
	}
	if len(in.ExternalIDs) > MaxSignalCandidates {
		return nil, invalid("external_ids", fmt.Sprintf("at most %d", MaxSignalCandidates))
	}
	ids := make([]string, 0, len(in.ExternalIDs))
	for _, id := range in.ExternalIDs {
		if signalExternalIDForm.MatchString(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return []string{}, nil
	}
	stored, err := s.store.StoredSignalIDs(ctx, actor.OrgID, in.Source, ids)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(stored, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// SaveSignals stores a batch of ranked matches: each NEW, or
// BELOW_THRESHOLD (stripped to its id, URL and score) under the monitor's
// minimum score. One the org already has is left as it is (Duplicates), so
// a retried save changes nothing. A signal that names an id the run never
// fetched, a source a save does not take, or a bad id, URL or score is
// refused on its own; the others are stored. A NEW draft is claims-checked:
// one with a blocking finding is blanked, and its why says so. It sweeps
// the org's retention first.
func (s *service) SaveSignals(ctx context.Context, actor Actor, in SaveSignalsInput) (SaveSignalsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return SaveSignalsResult{}, err
	}
	switch {
	case len(in.Signals) == 0:
		return SaveSignalsResult{}, invalid("signals", "at least one")
	case len(in.Signals) > MaxSaveSignals:
		return SaveSignalsResult{}, invalid("signals", fmt.Sprintf("at most %d", MaxSaveSignals))
	case len(in.CandidateIDs) > MaxSignalCandidates:
		return SaveSignalsResult{}, invalid("candidate_ids", fmt.Sprintf("at most %d", MaxSignalCandidates))
	}
	// Each monitor named, with its minimum score; a monitor the org does
	// not have fails the save.
	minScores := map[string]float64{"": DefaultSignalMinScore}
	for _, sig := range in.Signals {
		id := sig.MonitorID
		if id == "" {
			id = in.MonitorID
		}
		if _, ok := minScores[id]; ok {
			continue
		}
		mon, err := s.store.GetSignalMonitor(ctx, actor.OrgID, id)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return SaveSignalsResult{}, &LinkError{Field: "monitor_id", ID: id}
			}
			return SaveSignalsResult{}, err
		}
		minScores[id] = DefaultSignalMinScore
		if mon.MinScore != nil {
			minScores[id] = *mon.MinScore
		}
	}
	now := s.now()
	if _, err := s.store.SweepSignals(ctx, actor.OrgID, now); err != nil {
		return SaveSignalsResult{}, err
	}
	out := SaveSignalsResult{NewIDs: []string{}}
	var rows []*store.GtmSignal
	seen := map[string]bool{}
	for i, sig := range in.Signals {
		if sig.MonitorID == "" {
			sig.MonitorID = in.MonitorID
		}
		row, reason := s.signalRow(actor, in, sig, minScores[sig.MonitorID], now)
		if reason == "" && seen[row.Source+"\x00"+row.ExternalID] {
			reason = "listed twice in this save"
		}
		if reason != "" {
			out.Refused = append(out.Refused, SaveSignalRefusal{Index: i, ExternalID: sig.ExternalID, Reason: reason})
			continue
		}
		seen[row.Source+"\x00"+row.ExternalID] = true
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return out, nil
	}
	for _, r := range rows {
		s.checkSignalDraft(ctx, actor, r)
	}
	ids, err := s.store.InsertSignals(ctx, rows)
	if err != nil {
		return SaveSignalsResult{}, err
	}
	for _, r := range rows {
		switch {
		case !slices.Contains(ids, r.ID):
			out.Duplicates++
		case r.Status == string(SignalBelowThreshold):
			out.BelowThreshold++
		default:
			out.NewIDs = append(out.NewIDs, r.ID)
		}
	}
	return out, nil
}

// signalRow is sig as a row for a save, or why it is refused.
func (s *service) signalRow(actor Actor, in SaveSignalsInput, sig SignalInput, minScore float64, now time.Time) (*store.GtmSignal, string) {
	sig.URL = strings.TrimSpace(sig.URL)
	switch {
	case !slices.Contains(signalSavedSources, sig.Source):
		return nil, "unknown source (a pasted thread is CreateSignal's)"
	case !signalExternalIDForm.MatchString(sig.ExternalID):
		return nil, "external_id: 1 to 200 of A-Z a-z 0-9 : _ . -"
	case len(in.CandidateIDs) > 0 && !slices.Contains(in.CandidateIDs, sig.ExternalID):
		return nil, "not one of this run's candidates"
	case math.IsNaN(sig.Score) || sig.Score < 0 || sig.Score > 1:
		return nil, "score: 0 to 1"
	case sig.DraftKind != "" && !slices.Contains(signalDraftKinds, sig.DraftKind):
		return nil, "unknown draft_kind"
	}
	if sig.URL != "" {
		if err := checkHTTPSURL("url", sig.URL); err != nil {
			return nil, err.Error()
		}
	}
	kind := sig.DraftKind
	if kind == "" {
		kind = SignalDraftReply
	}
	if sig.Source == SignalSourceHN {
		kind = SignalDraftTalkingPoints
	}
	score := sig.Score
	row := &store.GtmSignal{
		ID: ulid.Make().String(), OrgID: actor.OrgID, MonitorID: strPtrOrNil(sig.MonitorID),
		Source: string(sig.Source), ExternalID: sig.ExternalID, URL: sig.URL,
		Kind: signalText(sig.Kind, maxSignalKind), PostedAt: utcPtr(sig.PostedAt), Score: &score,
		DraftKind: string(kind), Status: string(SignalNew), RunID: signalText(in.RunID, maxSignalRunID),
		CreatedBy: actor.UserID, CreatedByKind: string(actor.writtenBy()), Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	if score < minScore {
		row.Status = string(SignalBelowThreshold)
		return row, ""
	}
	row.WhereLabel, row.Author = signalText(sig.WhereLabel, maxSignalWhere), signalText(sig.Author, maxSignalAuthor)
	row.Title, row.Excerpt = signalText(sig.Title, maxSignalTitle), signalText(sig.Excerpt, maxSignalExcerpt)
	row.Fit, row.Why, row.DraftMd = sig.Fit, signalText(sig.Why, maxSignalWhy), signalText(sig.DraftMD, maxSignalDraft)
	return row, ""
}

// signalDraftBlocked is what a draft the claims check refused leaves in
// its signal's why.
const signalDraftBlocked = "Draft removed: it states a claim the facts registry does not back."

// checkSignalDraft runs the claims check on a NEW row's draft: a draft with
// a blocking finding, or one the check could not read, is blanked and its
// why says so. A reply to a stranger states nothing about the product that
// is not a fact the org holds.
func (s *service) checkSignalDraft(ctx context.Context, actor Actor, r *store.GtmSignal) {
	if r.Status != string(SignalNew) || r.DraftMd == "" {
		return
	}
	res, err := s.CheckClaims(ctx, actor, CheckClaimsInput{Text: r.DraftMd})
	if err == nil && !res.Blocking {
		return
	}
	if err != nil {
		s.log.WarnContext(ctx, "gtm: a signal draft's claims check failed; the draft is dropped", "error", err)
	}
	r.DraftMd = ""
	r.Why = signalText(strings.TrimSpace(r.Why+" "+signalDraftBlocked), maxSignalWhy)
}

// signalText is third-party or model text as a column holds it
// (cleanText), trimmed and cut to n characters.
func signalText(v string, n int) string {
	v = strings.TrimSpace(cleanText(v))
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	cut, _ := clipChars(v, n-1)
	return strings.TrimSpace(cut) + "…"
}

// MarkSignalsDigested records that a digest listed ids (the org's): a
// watcher's next run lists only the rest. It returns how many it marked.
func (s *service) MarkSignalsDigested(ctx context.Context, actor Actor, ids []string) (int64, error) {
	if err := s.admit(ctx, actor); err != nil {
		return 0, err
	}
	if len(ids) > MaxMarkSignals {
		return 0, invalid("ids", fmt.Sprintf("at most %d", MaxMarkSignals))
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return s.store.MarkSignalsDigested(ctx, actor.OrgID, ids, s.now())
}

// --- rows ---

func signalMonitorFromRow(r *store.GtmSignalMonitor) SignalMonitor {
	m := SignalMonitor{
		ID: r.ID, Name: r.Name, BriefMD: r.BriefMd, Queries: map[string][]string{}, ExcludeTerms: r.ExcludeTerms,
		CampaignID: deref(r.CampaignID), Status: SignalMonitorStatus(r.Status),
		CreatedBy: r.CreatedBy, CreatedByKind: WrittenBy(r.CreatedByKind),
		UpdatedBy: r.UpdatedBy, UpdatedByKind: WrittenBy(r.UpdatedByKind),
		Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.MinScore != nil {
		m.MinScore = *r.MinScore
	}
	if len(r.Queries) > 0 {
		// A row the service wrote always decodes; one that does not is
		// shown with no queries rather than failing the list.
		_ = json.Unmarshal(r.Queries, &m.Queries)
	}
	if m.ExcludeTerms == nil {
		m.ExcludeTerms = []string{}
	}
	return m
}

func signalFromRow(r *store.GtmSignal) Signal {
	return Signal{
		ID: r.ID, MonitorID: deref(r.MonitorID), Source: SignalSource(r.Source), ExternalID: r.ExternalID,
		URL: r.URL, Kind: r.Kind, WhereLabel: r.WhereLabel, Author: r.Author, Title: r.Title, Excerpt: r.Excerpt,
		PostedAt: r.PostedAt, Score: r.Score, Fit: r.Fit, Why: r.Why, DraftMD: r.DraftMd,
		DraftKind: SignalDraftKind(r.DraftKind), Status: SignalStatus(r.Status), RepliedURL: deref(r.RepliedURL),
		DecidedBy: r.DecidedBy, DecidedAt: r.DecidedAt, DismissReason: r.DismissReason,
		ContactID: deref(r.ContactID), ItemID: deref(r.ItemID), RunID: r.RunID,
		CreatedBy: r.CreatedBy, CreatedByKind: WrittenBy(r.CreatedByKind), DigestedAt: r.DigestedAt,
		Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
