// Copyright (c) 2025 Reliant Labs
package handlers

// Each activity that decides by its run's limit says here whether it was given
// what the limit is read from; RegisterAll asks, and refuses to start a worker
// with a database that has one which cannot read it.

// ReadsRunLimit reports whether the limit can be read.
func (a *ActionActivity) ReadsRunLimit() bool { return a.launches != nil && a.limits.readsChats() }

// ReadsRunLimit reports whether the limit can be read.
func (a *AutomationApprovalActivity) ReadsRunLimit() bool {
	return a.executor != nil && a.executor.ReadsRunLimit()
}

// ReadsRunLimit reports whether the limit can be read.
func (a *CallLLMActivity) ReadsRunLimit() bool { return a.triggers != nil && a.limits.readsChats() }

// ReadsRunLimit for a compaction, which builds its request as the thread's
// turns do.
func (a *CompactActivity) ReadsRunLimit() bool {
	return a.requests != nil && a.requests.ReadsRunLimit()
}

// ReadsRunLimit reports whether the limit can be read.
func (a *ExecuteToolsActivity) ReadsRunLimit() bool {
	return a.triggers != nil && a.limits.readsChats()
}

// ReadsRunLimit reports whether the limit can be read.
func (a *InvokeToolActivity) ReadsRunLimit() bool {
	return a.executeTools != nil && a.executeTools.ReadsRunLimit()
}

// ReadsRunLimit reports whether the limit can be read.
func (a *LoadWorkflowActivity) ReadsRunLimit() bool {
	return a.launches != nil && a.limits.readsChats()
}
