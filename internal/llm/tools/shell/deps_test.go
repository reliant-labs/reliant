// Copyright (c) 2025 Reliant Labs
package shell

import "github.com/reliant-labs/reliant/internal/store"

// The background_processes store is what SetRepository takes: the repository
// facade no longer carries these rows.
var _ ProcessStore = store.BackgroundProcessExtStore(nil)
