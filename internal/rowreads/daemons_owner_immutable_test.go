// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// Ownership of a daemon row is immutable: a second user upserting the same id
// gets the sentinel and the row is untouched.
func TestUpsertDaemonNeverChangesOwner(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	id := uuid.NewString()
	host := "owner-host"

	if err := Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: "user-A", Hostname: &host}); err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	// Same owner may refresh.
	if err := Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: "user-A", Hostname: &host}); err != nil {
		t.Fatalf("owner re-upsert: %v", err)
	}

	evil := "evil-host"
	err := Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: "user-B", Hostname: &evil})
	if !errors.Is(err, db.ErrDaemonOwnedByAnotherUser) {
		t.Fatalf("foreign upsert err = %v, want ErrDaemonOwnedByAnotherUser", err)
	}

	got, err := store.GetDaemon(ctx, repo.ORM(), id)
	if err != nil {
		t.Fatalf("GetDaemon: %v", err)
	}
	if got.UserID != "user-A" {
		t.Errorf("owner = %q, want user-A", got.UserID)
	}
	if got.Hostname == nil || *got.Hostname != host {
		t.Errorf("hostname changed by refused upsert: %v", got.Hostname)
	}
}

// A foreign user cannot take over another user's attachment lease either.
func TestUpsertDaemonAttachmentRefusesForeignOwner(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	id := uuid.NewString()

	if err := Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: "user-A"}); err != nil {
		t.Fatal(err)
	}
	if err := Of(repo).UpsertDaemonAttachment(ctx, &db.DaemonAttachment{DaemonID: id, UserID: "user-A", Source: db.DaemonAttachmentSourceInbound}); err != nil {
		t.Fatalf("owner attach: %v", err)
	}
	err := Of(repo).UpsertDaemonAttachment(ctx, &db.DaemonAttachment{DaemonID: id, UserID: "user-B", Source: db.DaemonAttachmentSourceInbound})
	if !errors.Is(err, db.ErrDaemonOwnedByAnotherUser) {
		t.Fatalf("foreign attach err = %v, want ErrDaemonOwnedByAnotherUser", err)
	}
}
