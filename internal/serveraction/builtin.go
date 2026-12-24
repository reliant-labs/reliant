// Copyright (c) 2025 Reliant Labs
package serveraction

// builtinSpecs is every server action Reliant ships, declared here, in one
// static list, so that validation in the API server, the CLI and the worker
// resolves a `uses:` identically without linking any implementation.
//
// The pipeline's actions are declared here by the tasks that implement them,
// each with its Handler bound on the worker (app.WorkerServerActions). Every
// one of them is in a pipeline group, so runs only while the server's
// pipeline.enabled switch is on.
func builtinSpecs() []Spec {
	return append(append(append(append(prSpecs(), queueSpecs()...), sweepSpecs()...), grantSpecs()...), memorySpecs()...)
}

// pipelineGroups are the action groups (namespaces) the pipeline.enabled
// switch turns on and off together. Any other group is switched on its own
// by Config.Groups, and is off unless it is (TestEveryBuiltinActionHasAGroup).
var pipelineGroups = map[string]bool{"pipeline": true, "pr": true, "queue": true, "sweep": true}

// GroupMemory is memory's actions (reliant/memory.*): a workflow's
// consolidation step, and any workflow step's own state (recall, remember).
const GroupMemory = "memory"

// DefaultGroups is the groups outside the pipeline that every server runs
// unless told otherwise, as Config.Groups (app.WorkerServerActions). Memory
// is on for everyone (owner ruling): its actions act only on the run owner's
// own memory.
func DefaultGroups() map[string]bool {
	return map[string]bool{GroupMemory: true}
}

// The memory group's actions (internal/memory: PrepareConsolidation and
// ApplyConsolidation; MEMORY_DESIGN.md §5.4). Consolidation is a step of a
// workflow run of the owner's, never a Reliant job: prepare reads, the run's
// own model step extracts (on the owner's billing), apply writes.
const (
	MemoryPrepareConsolidation = "reliant/memory.prepare_consolidation@1"
	MemoryApplyConsolidation   = "reliant/memory.apply_consolidation@1"
)

// The memory group's generic actions (internal/memory: Recall and Remember):
// a workflow's deterministic steps read and keep the run's own state in the
// run's memory namespaces (Invocation.Memory), as the run's owner.
const (
	MemoryRecall   = "reliant/memory.recall@1"
	MemoryRemember = "reliant/memory.remember@1"
)

func memorySpecs() []Spec {
	date := func(what string) map[string]any {
		return map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`, "description": what}
	}
	str := func(minLen, maxLen int, what string) map[string]any {
		return map[string]any{"type": "string", "minLength": minLen, "maxLength": maxLen, "description": what}
	}
	tags := map[string]any{"type": "array", "maxItems": 16, "items": str(1, 100, "A tag."),
		"description": "Tags the workflow matches its own facts on; they mean what it says they mean."}
	timestamp := func(what string) map[string]any {
		return map[string]any{"type": "string", "format": "date-time", "description": what}
	}
	// A model's output is passed through: its objects may carry keys this
	// version does not read.
	open := func(required []string, props map[string]any) map[string]any {
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		return schema
	}
	fact := open(nil, map[string]any{
		"kind": map[string]any{"type": "string", "enum": []any{"preference", "fact", "decision", "feedback", "pointer", "note", "gotcha"}},
		"scope": map[string]any{"type": "string", "enum": []any{"", "user", "project", "repo", "org"},
			"description": "A suggestion; never widened past what the thread's chat permits."},
		"about_person": map[string]any{"type": "boolean", "description": "File it in general rather than the thread's namespace."},
		"subject":      map[string]any{"type": "string"},
		"body":         map[string]any{"type": "string"},
		"citations":    map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		"user_quote": map[string]any{"type": "string",
			"description": "The owner's own words the fact rests on, verbatim; without it a fact needs a code citation."},
	})
	result := open([]string{"thread_id"}, map[string]any{
		"thread_id": str(1, 200, "The batch thread this result is for."),
		"episode": open(nil, map[string]any{
			"title":     map[string]any{"type": "string"},
			"goal":      map[string]any{"type": "string", "description": "What the chat set out to do."},
			"summary":   map[string]any{"type": "string"},
			"outcome":   map[string]any{"type": "string"},
			"open_ends": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "What it left unfinished or undecided."},
			"refs": map[string]any{"type": "array",
				"description": "What it touched (strings or {kind, ref}); stored after the refs memory reads from the chat's own tool calls."},
		}),
		"decisions": map[string]any{"type": "array", "maxItems": 20, "items": open([]string{"op"}, map[string]any{
			"op":        map[string]any{"type": "string", "enum": []any{"add", "reinforce", "supersede", "noop", "conflict", "duplicate"}},
			"target_id": map[string]any{"type": "string"},
			"fact":      fact,
		})},
	})
	namespace := map[string]any{"type": "string", "pattern": `^[a-z][a-z0-9-]{0,31}$`}
	kinds := []any{"preference", "fact", "decision", "feedback", "pointer", "note", "gotcha"}
	stepTags := map[string]any{"type": "array", "maxItems": 16, "items": str(1, 100, "A tag."),
		"description": "Tags the workflow matches facts on."}
	key := str(1, 200, "A stable key: the one live fact the run's owner keeps under it in the run's write namespace "+
		"(\"last-seen-pr:acme/api\"). Writing it again supersedes the value it held.")
	return []Spec{
		{
			Name: MemoryRecall,
			Description: "Find facts in the run owner's memory, in the run's memory namespaces (its workflow's `memory:` read set), " +
				"as the run's chat may see them: by words, kinds and tags, or the one fact kept under a key. Reads only.",
			Params: map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"query": str(1, 500, "Words to search for, OR'ed; absent lists the newest."),
					"kinds": map[string]any{"type": "array", "maxItems": 7, "items": map[string]any{"type": "string", "enum": kinds}},
					"tags":  stepTags,
					"key":   key,
					"namespaces": map[string]any{"type": "array", "minItems": 1, "maxItems": 8, "items": namespace,
						"description": "Narrow to these namespaces, each one the run reads; absent reads the whole read set."},
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20},
				},
			},
		},
		{
			Name: MemoryRemember,
			Description: "Keep one fact in the run owner's memory, in the run's write namespace, as the run's chat may write it. " +
				"With a key it replaces the fact that key held (a cursor, a last-seen value). A run on a schedule or any other " +
				"unattended trigger writes an unconfirmed fact. Idempotent per execution, or on idempotency_key.",
			Params: map[string]any{
				"type": "object", "additionalProperties": false, "required": []any{"subject", "body"},
				"properties": map[string]any{
					"subject":         str(1, 200, "The fact's subject."),
					"body":            str(1, 2000, "The fact."),
					"kind":            map[string]any{"type": "string", "enum": kinds, "description": "Default note."},
					"scope":           map[string]any{"type": "string", "enum": []any{"user", "project", "repo", "org"}, "description": "Default: the narrowest the fact fits (see remember)."},
					"repo_key":        str(1, 300, "The repository a repo fact is about (projects.remote_key form)."),
					"tags":            stepTags,
					"key":             key,
					"expires_at":      timestamp("When it stops being served; in the future. Default: 90 days, 30 for an unconfirmed fact."),
					"idempotency_key": str(1, 200, "Written once per key, across runs; absent writes once per node execution."),
					"untrusted": map[string]any{"type": "boolean",
						"description": "The fact comes from text someone outside wrote (an email, a web page): it stays unconfirmed."},
				},
			},
			Mutates: true,
		},
		{
			Name: MemoryPrepareConsolidation,
			Description: "Select the run owner's chats to learn from since the last consolidation, with the facts each is " +
				"reconciled against, plus the owner's weekly memory review and routine facts. Reads only; makes no model call.",
			Params: map[string]any{
				"type": "object", "additionalProperties": false, "required": []any{"local_date"},
				"properties": map[string]any{
					"local_date":       date("The run's date in its trigger's time zone (YYYY-MM-DD)."),
					"max_threads":      map[string]any{"type": "integer", "minimum": 1, "maximum": 40},
					"max_input_tokens": map[string]any{"type": "integer", "minimum": 1000, "maximum": 250000},
				},
			},
		},
		{
			Name: MemoryApplyConsolidation,
			Description: "Write what the run's model step learned from the owner's chats (as candidates unless corroborated), " +
				"retire expired facts, flag near-duplicates for the weekly review, advance the watermark; and write the run's " +
				"own memory: the review shown, routine facts. Idempotent on the batch.",
			Params: map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"batch_id":        str(1, 400, "prepare_consolidation's batch_id; absent applies only the run's own writes."),
					"results":         map[string]any{"type": "array", "maxItems": 100, "items": result},
					"model_cost_usd":  map[string]any{"type": "number", "minimum": 0},
					"review_shown_on": date("Mark the weekly review shown on this date."),
					"daily_note": map[string]any{
						"type": "object", "additionalProperties": false, "required": []any{"local_date", "subject", "body"},
						"properties": map[string]any{
							"local_date": date("The brief's date: one note per date."),
							"subject":    str(1, 200, "The note's subject."),
							"body":       str(1, 2000, "The note."),
							"tags":       tags,
						},
					},
					"routine_facts": map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{
						"type": "object", "additionalProperties": false, "required": []any{"kind", "subject", "body"},
						"properties": map[string]any{
							"kind":       map[string]any{"type": "string", "enum": []any{"note", "preference"}},
							"subject":    str(1, 200, "The fact's subject."),
							"body":       str(1, 2000, "The fact."),
							"tags":       tags,
							"expires_at": timestamp("When it stops being served (a snooze's end); in the future."),
							"never_expires": map[string]any{"type": "boolean",
								"description": "Keep a preference the person asked for past the usual 90 days; not with expires_at."},
							"valid_from":      timestamp("Start of its validity window."),
							"valid_to":        timestamp("End of its validity window."),
							"idempotency_key": str(1, 200, "Written once per key."),
						},
					}},
				},
			},
			Mutates: true,
		},
	}
}

// PipelineRequestGrant asks the run's owner, with an approval card in the
// run's chat, to grant pipeline capabilities to the run's activation on its
// machine pool (internal/pipeline/grants.RequestGrant).
const PipelineRequestGrant = "reliant/pipeline.request_grant@1"

func grantSpecs() []Spec {
	return []Spec{{
		Name: PipelineRequestGrant,
		Description: "Ask the owner, with an approval card in this chat, to grant this activation a pipeline capability " +
			"(approve: its review verdicts count; land: the merge queue may merge what it approved) on its machine pool. " +
			"Never granted without the owner's approval.",
		Params: map[string]any{
			"type": "object", "additionalProperties": false, "required": []any{"capabilities"},
			"properties": map[string]any{
				"capabilities": map[string]any{
					"type": "array", "minItems": 1, "uniqueItems": true,
					"items":       map[string]any{"type": "string", "enum": []any{"approve", "land"}},
					"description": "The capabilities to ask for.",
				},
				"repo_id": map[string]any{"type": "string", "minLength": 1,
					"description": "Limit the grant to one enrolled repository of the run's project (pipeline_repos.id); absent for every one."},
				"reason": map[string]any{"type": "string", "maxLength": 500,
					"description": "Why the activation needs it, shown on the card."},
			},
		},
		Mutates: true,
	}}
}

// SweepPR is the daily PR sweep (pipeline build plan M13;
// internal/pipeline/practions.Sweep).
const SweepPR = "reliant/sweep.pr@1"

// sweepChecks mirrors practions.SweepChecks (TestSweepSpecNamesEveryCheck).
var sweepChecks = []any{"superseded", "stuck_in_queue", "stale_needs_person", "draft_abandoned", "stale_pr"}

func sweepSpecs() []Spec {
	return []Spec{{
		Name: SweepPR,
		Description: "Find the run's project's open PRs that fell through the cracks and act on each once: " +
			"wake the pr workflow, close it with cited evidence, or ask a person. Shadow mode records its GitHub writes only.",
		Params: map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"checks": map[string]any{
					"type": "array", "items": map[string]any{"type": "string", "enum": sweepChecks},
					"description": "The checks to run; empty or absent runs every one.",
				},
			},
		},
		Mutates: true,
	}}
}

// QueueEnqueue is the queue.enqueue action (pipeline build plan M7;
// internal/mergequeue.EnqueueHandler).
const QueueEnqueue = "reliant/queue.enqueue@1"

func queueSpecs() []Spec {
	return []Spec{{
		Name:        QueueEnqueue,
		Description: "Put the PR's current head in the merge queue, if the server finds it admissible",
		Params: map[string]any{
			"type":                 "object",
			"required":             []any{"record_id"},
			"additionalProperties": false,
			"properties": map[string]any{
				"record_id": map[string]any{"type": "string", "minLength": 1},
				"head":      map[string]any{"type": "string"},
			},
		},
		Mutates: true,
	}}
}

// The pr.* actions (pipeline build plan M5; internal/pipeline/practions).
// Each takes the PR's record id, which a pr_pipeline trigger renders as
// `{{ trigger.record.id }}`.
const (
	PRNext        = "reliant/pr.next@1"
	PRVerdict     = "reliant/pr.verdict@1"
	PRChecked     = "reliant/pr.checked@1"
	PRPushed      = "reliant/pr.pushed@1"
	PRClose       = "reliant/pr.close@1"
	PRNeedsPerson = "reliant/pr.needs_person@1"
)

// withLocator makes an object schema name its PR either way: record_id, or
// repository and number.
func withLocator(schema map[string]any) map[string]any {
	delete(schema, "required")
	schema["anyOf"] = []any{
		map[string]any{"required": []any{"record_id"}},
		map[string]any{"required": []any{"repository", "number"}},
	}
	return schema
}

func prSpecs() []Spec {
	recordID := map[string]any{"type": "string", "minLength": 1,
		"description": "The PR's record id (pr_records.id): trigger.record.id."}
	from := func(what string) map[string]any {
		return map[string]any{"type": "string", "minLength": 1, "description": what}
	}
	object := func(required []string, props map[string]any) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": props}
	}
	return []Spec{
		{
			Name: PRNext,
			Description: "Decide what a pull request needs next (review, fix, enqueue, close, escalate or none) " +
				"from its pipeline state and its head on GitHub; a low-risk head passes here with no model.",
			Params: withLocator(object(nil, map[string]any{
				"record_id": recordID,
				"repository": map[string]any{"type": "string", "minLength": 1,
					"description": "The PR's repository as owner/name, with number, when the record id is not known (a GitHub firing): trigger.record.repository."},
				"number": map[string]any{"type": "integer", "minimum": 1, "description": "The PR's number, with repository: trigger.record.number."},
				"comment": map[string]any{
					"type": "object", "description": "The review or issue comment that woke the run, if one did: it becomes a blocker for the fixer.",
					"properties": map[string]any{
						"id":     map[string]any{"type": []any{"string", "integer"}},
						"body":   map[string]any{"type": "string"},
						"author": map[string]any{"type": "string"},
						"path":   map[string]any{"type": "string"},
						"line":   map[string]any{"type": []any{"integer", "null"}},
					},
				},
			})),
			Mutates: true,
		},
		{
			Name: PRVerdict,
			Description: "Record a reviewer's verdict on the PR's head. Only an engine-owned review node " +
				"(role: reviewer) of a built-in workflow, or of the repository's file at its base branch, may write one.",
			Params: object([]string{"record_id", "from"}, map[string]any{
				"record_id": recordID,
				"from":      from("The id of the review node whose verdict to record."),
			}),
			Mutates: true,
		},
		{
			Name:        PRChecked,
			Description: "Record the fixer's scoped check (lint, affected tests, build) and say whether to fix again, push or escalate.",
			Params: object([]string{"record_id", "from"}, map[string]any{
				"record_id": recordID,
				"from":      from("The id of the run node that ran the check."),
			}),
			Mutates: true,
		},
		{
			Name:        PRPushed,
			Description: "Record that the fixer's attempt was pushed; the PR is decided again on its new head.",
			Params: object([]string{"record_id"}, map[string]any{
				"record_id": recordID,
				"from":      from("The id of the node that pushed, when its output names the pushed head."),
			}),
			Mutates: true,
		},
		{
			Name:        PRClose,
			Description: "Close the PR with a comment citing the evidence (a superseded or duplicate PR). Shadow mode records it only.",
			Params: object([]string{"record_id", "evidence"}, map[string]any{
				"record_id": recordID,
				"evidence":  map[string]any{"description": "What shows the PR should close: text, or pr.next's evidence."},
			}),
			Mutates: true,
		},
		{
			Name:        PRNeedsPerson,
			Description: "Hand the PR to a person: an Inbox item and one PR comment, re-paged every 2 hours until someone acts.",
			Params: object([]string{"record_id", "reason"}, map[string]any{
				"record_id": recordID,
				"reason":    map[string]any{"type": "string", "minLength": 1, "description": "Why a person is needed, in plain words."},
			}),
			Mutates: true,
		},
	}
}
