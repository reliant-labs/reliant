// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"

	"github.com/reliant-labs/reliant/internal/store"
)

// The share-link half of fakeStore. Share links are tested over the real
// store (share_test.go): the fake refuses every call.

var errFakeShare = errors.New("fakeStore: share links are tested over Postgres")

func (f *fakeStore) CreateShareLink(context.Context, *store.GtmShareLink) error { return errFakeShare }

func (f *fakeStore) GetShareLink(context.Context, string, string) (*store.GtmShareLink, error) {
	return nil, errFakeShare
}

func (f *fakeStore) ShareLinkByTokenHash(context.Context, string) (*store.GtmShareLink, error) {
	return nil, errFakeShare
}

func (f *fakeStore) UpdateShareLink(context.Context, *store.GtmShareLink, int32) error {
	return errFakeShare
}

func (f *fakeStore) ListShareLinks(context.Context, ShareLinkFilter) ([]*store.GtmShareLink, error) {
	return nil, errFakeShare
}

func (f *fakeStore) RecordShareView(context.Context, *store.GtmShareView, bool, int) (bool, error) {
	return false, errFakeShare
}

func (f *fakeStore) ListShareViews(context.Context, string, string, int, int) ([]*store.GtmShareView, error) {
	return nil, errFakeShare
}
