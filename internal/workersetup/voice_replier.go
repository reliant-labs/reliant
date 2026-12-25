// Copyright (c) 2025 Reliant Labs
package workersetup

import (
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/reliant/internal/modelprefs"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// VoiceSettings is the settings a voice reply reads: the account routing's,
// and the person's model preferences.
type VoiceSettings interface {
	AccountRoutingStore
	modelprefs.SettingsReader
}

// VoiceReplierDeps is what a voice call's replies are made with.
type VoiceReplierDeps struct {
	Accounts    AccountStore
	OrgAccounts OrgKeyNoticeStore
	Settings    VoiceSettings
	DB          orm.Context
	Recorder    handlers.AccountLimitRecorder
	Usage       handlers.LLMUsageRecorder
}

// NewVoiceReplier makes voice replies over the routing the worker's calls use
// (accountRouting): the same accounts, limits and funding rules.
func NewVoiceReplier(d VoiceReplierDeps) (*handlers.VoiceReplier, error) {
	return handlers.NewVoiceReplier(accountRouting(d.Accounts, d.OrgAccounts, d.Settings, d.DB, d.Recorder), d.Usage, d.Settings)
}
