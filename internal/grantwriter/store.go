package grantwriter

import "github.com/reliant-labs/forge/internal/grantwriter/baostore"

func storeStatus(err error) int { return baostore.Status(err) }
