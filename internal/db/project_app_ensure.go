package db

import "github.com/reliant-labs/reliant/internal/store"

// EnsureProjectForAppInput is a deployed forge app control-plane wants a project for
// (store.EnsureProjectForApp).
type EnsureProjectForAppInput = store.EnsureProjectForAppInput

// EnsureProjectForAppResult is the project that now links the app, and whether this call created it.
type EnsureProjectForAppResult = store.EnsureProjectForAppResult

// LinkAppToProjectInput is a hosted app control-plane wants an owning project
// for (store.LinkAppToProject).
type LinkAppToProjectInput = store.LinkAppToProjectInput

// LinkAppToProjectResult is the project that owns the app, and how.
type LinkAppToProjectResult = store.LinkAppToProjectResult

// DeleteProjectCreatedForAppInput is a hosted app whose deploy-made project
// control-plane wants gone with it (store.DeleteProjectCreatedForApp).
type DeleteProjectCreatedForAppInput = store.DeleteProjectCreatedForAppInput

// DeleteProjectCreatedForAppResult is what was done with the app's project.
type DeleteProjectCreatedForAppResult = store.DeleteProjectCreatedForAppResult
