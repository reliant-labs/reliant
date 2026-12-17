// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"slices"
	"sort"

	"github.com/reliant-labs/reliant/internal/store"
)

// The work ledger and the source-key reads, in memory (pgstore_work.go).

func workKey(orgID, workflowKey string, kind WorkSubjectKind, subjectID string) [4]string {
	return [4]string{orgID, workflowKey, string(kind), subjectID}
}

func (f *fakeStore) wk() map[[4]string]*store.GtmWorkAttempt {
	if f.work == nil {
		f.work = map[[4]string]*store.GtmWorkAttempt{}
	}
	return f.work
}

func (f *fakeStore) GetWorkAttempts(_ context.Context, orgID, workflowKey string, kind WorkSubjectKind, ids []string) ([]*store.GtmWorkAttempt, error) {
	var out []*store.GtmWorkAttempt
	for _, id := range ids {
		if r, ok := f.wk()[workKey(orgID, workflowKey, kind, id)]; ok {
			c := *r
			out = append(out, &c)
		}
	}
	return out, nil
}

func (f *fakeStore) ListSubjectWorkAttempts(_ context.Context, orgID string, kind WorkSubjectKind, ids []string) ([]*store.GtmWorkAttempt, error) {
	var out []*store.GtmWorkAttempt
	for _, r := range f.wk() {
		if r.OrgID == orgID && r.SubjectKind == string(kind) && slices.Contains(ids, r.SubjectID) {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SubjectID != out[j].SubjectID {
			return out[i].SubjectID < out[j].SubjectID
		}
		return out[i].WorkflowKey < out[j].WorkflowKey
	})
	return out, nil
}

func (f *fakeStore) PutWorkAttempt(_ context.Context, row *store.GtmWorkAttempt) error {
	c := *row
	f.wk()[workKey(row.OrgID, row.WorkflowKey, WorkSubjectKind(row.SubjectKind), row.SubjectID)] = &c
	return nil
}

func (f *fakeStore) DeleteWorkAttempt(_ context.Context, orgID, workflowKey string, kind WorkSubjectKind, subjectID string) error {
	k := workKey(orgID, workflowKey, kind, subjectID)
	if _, ok := f.wk()[k]; !ok {
		return ErrNotFound
	}
	delete(f.wk(), k)
	return nil
}

func (f *fakeStore) DeleteSubjectWorkAttempts(_ context.Context, orgID string, kind WorkSubjectKind, subjectID string) error {
	for k, r := range f.wk() {
		if r.OrgID == orgID && r.SubjectKind == string(kind) && r.SubjectID == subjectID {
			delete(f.wk(), k)
		}
	}
	return nil
}

func (f *fakeStore) StoredContactSourceRefs(_ context.Context, orgID string, source ProspectSource, refs []string) ([]string, error) {
	var out []string
	for _, r := range f.pr().contacts {
		if r.OrgID == orgID && r.Source == string(source) && r.SourceRef != "" && slices.Contains(refs, r.SourceRef) && !slices.Contains(out, r.SourceRef) {
			out = append(out, r.SourceRef)
		}
	}
	return out, nil
}

func (f *fakeStore) FindItemByIdempotencyKey(_ context.Context, orgID, key string) (*store.GtmItem, error) {
	for _, r := range f.items {
		if r.OrgID == orgID && r.IdempotencyKey == key && key != "" {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}
