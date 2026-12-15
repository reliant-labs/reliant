// Copyright (c) 2025 Reliant Labs

package mcpauth

import "time"

// SetClock replaces the clock a Discoverer or Registrar reads.
func (d *Discoverer) SetClock(now func() time.Time) { d.now = now }

func (r *Registrar) SetClock(now func() time.Time) { r.now = now }

var BearerParams = bearerParams
