// Copyright (c) 2025 Reliant Labs

// Package pipelinestore is the PR pipeline's enrolment, projection and status
// queries (pipeline_repos and the PR records and queue rows read beside it),
// served by the generated stores over one database handle, for a consumer
// whose store role names these queries and, through Repo, the repository
// facade's remaining methods too.
//
// Each query is the internal/store function of the same name; its doc there
// says what it locks and which errors it returns. Every Set* is a
// compare-and-set on the version the caller read: a lost race is
// core.ErrPipelineVersionConflict.
//
//forge:exclude-contract: a set of generated stores over one handle; nothing to fake behind it
package pipelinestore

import (
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// Stores is the pipeline's enrolment (pipeline_repos), projection (pending
// config reads, PR records) and status queries over one database handle.
type Stores struct {
	store.PipelineRepoExtStore
	store.PipelineProjectionExtStore
	store.PipelineStatusExtStore
}

// New returns the pipeline's queries over db.
func New(db orm.Context) Stores {
	return Stores{
		PipelineRepoExtStore:       store.NewPipelineRepoExtStore(db),
		PipelineProjectionExtStore: store.NewPipelineProjectionExtStore(db),
		PipelineStatusExtStore:     store.NewPipelineStatusExtStore(db),
	}
}

// Repo is the repository facade (with rowreads' by-id reads) and the
// pipeline's queries over its database handle. The facade no longer carries
// those queries, so the embedded Stores are the only source of them.
type Repo struct {
	rowreads.Repo
	Stores
}

// WithRepo returns repo with the pipeline's queries over its handle, whose
// writes publish through the repository's update publisher: the tests' form.
// Production passes the app's publisher (Publishing). A nil repo yields the
// zero Repo.
func WithRepo(repo *db.Repo) Repo {
	if repo == nil {
		return Repo{}
	}
	return Publishing(repo, repo.UpdatePublisher())
}

// Publishing returns repo with the pipeline's queries over its handle, whose
// writes publish what they commit through pub. A nil repo yields the zero
// Repo.
func Publishing(repo *db.Repo, pub core.UpdatePublisher) Repo {
	if repo == nil {
		return Repo{}
	}
	return Repo{Repo: rowreads.Publishing(repo, pub), Stores: New(repo.ORM())}
}
