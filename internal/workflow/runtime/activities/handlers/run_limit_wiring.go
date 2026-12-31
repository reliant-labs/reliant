// Copyright (c) 2025 Reliant Labs
package handlers

// RunLimitReader is an activity that decides by its run's limit. RegisterAll
// refuses to start a worker with a database that has one which cannot read it.
type RunLimitReader interface {
	// ReadsRunLimit reports whether it was given what the limit is read from.
	ReadsRunLimit() bool
}

var (
	_ RunLimitReader = (*ActionActivity)(nil)
	_ RunLimitReader = (*AutomationApprovalActivity)(nil)
	_ RunLimitReader = (*CallLLMActivity)(nil)
	_ RunLimitReader = (*CompactActivity)(nil)
	_ RunLimitReader = (*ExecuteToolsActivity)(nil)
	_ RunLimitReader = (*InvokeToolActivity)(nil)
	_ RunLimitReader = (*LoadWorkflowActivity)(nil)
)

// ReadsRunLimit implements RunLimitReader.
func (a *ActionActivity) ReadsRunLimit() bool { return a.launches != nil && a.limits.readsChats() }

// ReadsRunLimit implements RunLimitReader.
func (a *AutomationApprovalActivity) ReadsRunLimit() bool {
	return a.executor != nil && a.executor.ReadsRunLimit()
}

// ReadsRunLimit implements RunLimitReader.
func (a *CallLLMActivity) ReadsRunLimit() bool { return a.triggers != nil && a.limits.readsChats() }

// ReadsRunLimit implements RunLimitReader: a compaction builds its request as
// the thread's turns do.
func (a *CompactActivity) ReadsRunLimit() bool {
	return a.requests != nil && a.requests.ReadsRunLimit()
}

// ReadsRunLimit implements RunLimitReader.
func (a *ExecuteToolsActivity) ReadsRunLimit() bool {
	return a.triggers != nil && a.limits.readsChats()
}

// ReadsRunLimit implements RunLimitReader.
func (a *InvokeToolActivity) ReadsRunLimit() bool {
	return a.executeTools != nil && a.executeTools.ReadsRunLimit()
}

// ReadsRunLimit implements RunLimitReader.
func (a *LoadWorkflowActivity) ReadsRunLimit() bool {
	return a.launches != nil && a.limits.readsChats()
}
