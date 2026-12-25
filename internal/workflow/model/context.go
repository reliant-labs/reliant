package model

// IterContext provides iteration context for loop CEL expressions.
type IterContext struct {
	Iteration int         `json:"iteration"`
	Index     int         `json:"index"`
	Item      interface{} `json:"item,omitempty"`
	Key       string      `json:"key,omitempty"`
}

// WorkflowContext provides workflow metadata for CEL expressions.
//
// Path, Branch and WorktreePath describe WHERE the evaluating scope runs, and
// are filled by the runtime from the execution context (see
// runtime.scopeEnvironment). Path is the scope's working directory and is never
// legitimately empty in a run that has one: a reference to workflow.path in a
// run without a directory is an evaluation error, not "" (see
// wfcel.CheckWorkflowPathReference). Branch and WorktreePath are empty when the
// scope is not the chat's own worktree.
//
// ChatID is the chat the run belongs to: the id its page is reached by
// (/workflows/runs/<chat_id>), so a run can link to itself from what it writes
// (a GitHub check run's details_url). Empty where no chat is known (an
// activation's form preview).
//
// Continuation is true for a run SendMessage started because a person replied
// in a chat whose previous run had already closed (completed or cancelled): a
// fresh run at graph entry that would otherwise look exactly like the chat's
// first run (same trigger, same inputs). It is false for a launch (StartChat,
// a trigger, a schedule, Run now), for a run resumed at its checkpoint, and
// for a message delivered to a run that is still going. An entry route reads
// it to answer a follow-up without redoing the first run's work.
type WorkflowContext struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ChatID       string `json:"chat_id"`
	Path         string `json:"path"`
	Branch       string `json:"branch"`
	Mode         string `json:"mode"`
	RunID        string `json:"run_id"`
	WorktreePath string `json:"worktree_path"`
	Continuation bool   `json:"continuation"`
}

// BuildIterContext creates an iteration context map for CEL evaluation.
func BuildIterContext(iteration int) map[string]interface{} {
	return map[string]interface{}{
		"iteration": iteration,
		"index":     iteration,
	}
}

// BuildParallelIterContext creates an iteration context for parallel loop CEL evaluation.
// Includes item (current element), index (position), and optionally key (map key).
func BuildParallelIterContext(index int, item interface{}, key string) map[string]interface{} {
	return map[string]interface{}{
		"iteration": index,
		"index":     index,
		"item":      item,
		"key":       key,
	}
}
