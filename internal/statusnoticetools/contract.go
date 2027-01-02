// Copyright (c) 2025 Reliant Labs

// Package statusnoticetools is the worker's tools.StatusNoticeController:
// status page notices through the control plane's StatusService.
//
// forge:outbound-io
//
// It is the outbound adapter to the control plane (StatusService, and
// DeployService for environment names). Its contract is the consumer's,
// tools.StatusNoticeController in internal/llm/tools: Service embeds it and
// adds nothing, so the two cannot drift. The graph node is internal/app's
// NewStatusNoticeController provider, an optional component (nil when
// self-hosted).
//
//forge:provided
package statusnoticetools

import "github.com/reliant-labs/reliant/internal/llm/tools"

// Service is the consumer's contract, tools.StatusNoticeController.
type Service interface {
	tools.StatusNoticeController
}
