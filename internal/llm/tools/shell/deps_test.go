// Copyright (c) 2025 Reliant Labs
package shell

import "github.com/reliant-labs/reliant/internal/store"

// The background_processes store is what SetRepository takes: the generated
// ext store serves these rows (the deleted repository facade once did).
var _ ProcessStore = store.BackgroundProcessExtStore(nil)
