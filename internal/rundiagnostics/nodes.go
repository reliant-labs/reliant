// Copyright (c) 2025 Reliant Labs
// Package rundiagnostics projects persisted node attempts for every run surface.
// It never exposes resolved inputs or arbitrary activity output.
//
//forge:exclude-contract: pure projection helpers, no service or outbound I/O
package rundiagnostics

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/reliant/internal/ptr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	RecordLimit = 200
	// The entire response's diagnostic text budget, not a per-node multiplier.
	TextBudget = 128 << 10
	TailBytes  = 8 << 10
	TailLines  = 50
	// Matches the SQL read cap. Never parse a partial JSON/secret value.
	ScanLimit = 16 << 10
)

// CommandUsage is u on the wire; nil when it has no figure.
func CommandUsage(u commandusage.Usage) *pb.CommandUsage {
	if !u.Known() {
		return nil
	}
	return &pb.CommandUsage{CpuMs: u.CPUMs, PeakMemoryBytes: u.PeakMemoryBytes, WrittenBytes: u.WrittenBytes}
}

// Nodes preserves attempt and loop identities instead of collapsing a failed
// iteration behind a later successful one. Rows arrive newest first. An action
// or invoke_tool attempt that reported is_error is failed, with what it
// reported as its error, though the run may have gone on past it
// (core.RunOutcomeFailureHandled).
func Nodes(rows []*core.StepExecution) []*pb.RunNodeExecution {
	if len(rows) > RecordLimit {
		rows = rows[:RecordLimit]
	}
	out := make([]*pb.RunNodeExecution, 0, len(rows))
	budget := TextBudget
	scanBudget := TextBudget
	for _, row := range rows {
		n := &pb.RunNodeExecution{Id: row.ID, WorkflowId: row.WorkflowID,
			NodeId: row.StepID, NodePath: ptr.From(row.NodePath), Activity: row.ActivityName,
			Status: "completed", Attempt: ptr.From(row.Attempt),
			CompletedAt: row.CreatedAt.Format(time.RFC3339Nano)}
		if row.DurationMs != nil {
			n.DurationMs = row.DurationMs
			n.StartedAt = row.CreatedAt.Add(-time.Duration(*row.DurationMs) * time.Millisecond).Format(time.RFC3339Nano)
		}
		n.Usage = CommandUsage(commandusage.Usage{CPUMs: row.CPUMs, PeakMemoryBytes: row.PeakMemoryBytes, WrittenBytes: row.WrittenBytes})
		if row.LoopNodeID != nil {
			n.LoopNodeId = *row.LoopNodeID
		}
		if row.LoopIteration != nil {
			iteration := int32(*row.LoopIteration)
			n.LoopIteration = &iteration
		}
		var output struct {
			Skipped bool   `json:"skipped"`
			Stdout  string `json:"stdout"`
			Stderr  string `json:"stderr"`
			// Message is the text a save_message node wrote. Shown only on a
			// failed node: a failure-outcome node's text is why the run failed.
			Message string `json:"message"`
			// IsError and Content are what an action or invoke_tool node
			// reported; the read carries them only for one that reported an
			// error.
			IsError bool   `json:"is_error"`
			Content string `json:"content"`
			Omitted bool   `json:"_diagnostic_omitted"`
		}
		outputJSON := ptr.From(row.OutputJSON)
		if len(outputJSON) > ScanLimit || len(outputJSON) > scanBudget {
			output.Omitted = true
		} else {
			scanBudget -= len(outputJSON)
			_ = json.Unmarshal([]byte(outputJSON), &output)
		}
		if row.ExitCode != nil {
			code := int32(*row.ExitCode)
			n.ExitCode = &code
		}
		switch {
		case row.ActivityName == "SkippedStep" || output.Skipped:
			n.Status = "skipped"
		case attemptFailed(row) || output.IsError:
			n.Status = "failed"
		}
		if strings.HasSuffix(row.ActivityName, "ExecuteRunStep") || n.ExitCode != nil {
			n.StdoutTail = bounded(output.Stdout, TailBytes, TailLines)
			n.StderrTail = bounded(output.Stderr, TailBytes, TailLines)
			if output.Omitted {
				n.StdoutTail = "[output omitted: safe diagnostic limit]"
			}
		}
		errorText := ptr.From(row.ErrorMessage)
		if len(errorText) > ScanLimit || len(errorText) > scanBudget {
			errorText = "[error omitted: safe diagnostic limit]"
		} else {
			scanBudget -= len(errorText)
		}
		// What the node itself said about failing: a save_message node's
		// text, or the content of a node that reported is_error.
		var said string
		switch {
		case row.ActivityName == "SaveMessage":
			said = output.Message
		case output.IsError:
			said = output.Content
		}
		if n.Status == "failed" && strings.TrimSpace(said) != "" && !strings.HasPrefix(errorText, "[error omitted") {
			if errorText != "" {
				errorText += ": "
			}
			errorText += said
		}
		if errorText == "" && n.Status == "failed" {
			switch {
			case n.ExitCode != nil:
				errorText = fmt.Sprintf("command exited with code %d", *n.ExitCode)
			case output.IsError:
				errorText = "the node reported is_error"
			default:
				errorText = "node reported failure"
			}
			if n.StderrTail != "" {
				errorText += ": " + n.StderrTail
			}
		}
		n.Error = bounded(errorText, 4096, TailLines)
		for _, text := range []*string{&n.Error, &n.StderrTail, &n.StdoutTail} {
			if len(*text) > budget {
				*text = "[diagnostic text omitted: response limit]"
				continue
			}
			budget -= len(*text)
		}
		out = append(out, n)
	}
	return out
}

// bounded redacts the complete stream BEFORE either presentation cut, so a
// cut can never hide the credential prefix a masking pattern depends on.
func bounded(s string, maxBytes, lines int) string {
	if len(s) > ScanLimit {
		return "[text omitted: safe diagnostic limit]"
	}
	s = logging.RedactDiagnosticText(s)
	s = strings.TrimRight(s, "\n")
	parts := strings.Split(s, "\n")
	truncated := len(parts) > lines
	if truncated {
		s = strings.Join(parts[len(parts)-lines:], "\n")
	}
	if len(s) > maxBytes {
		cut := len(s) - maxBytes
		for cut < len(s) && !utf8.RuneStart(s[cut]) {
			cut++
		}
		s = s[cut:]
		truncated = true
	}
	if truncated {
		s = "[earlier output omitted]\n" + s
	}
	return strings.ToValidUTF8(s, "")
}

// attemptFailed reports whether the attempt's own record says it failed: an
// error, success false, or a non-zero exit code.
func attemptFailed(row *core.StepExecution) bool {
	return ptr.From(row.ErrorMessage) != "" || row.Success != nil && !*row.Success || row.ExitCode != nil && *row.ExitCode != 0
}

// onlyReportedError reports whether the one thing wrong with an attempt is that
// it reported is_error. Its activity succeeded and the graph routed on the
// error, so it is never why a run failed.
func onlyReportedError(row *core.StepExecution) bool {
	if attemptFailed(row) || len(ptr.From(row.OutputJSON)) > ScanLimit {
		return false
	}
	var output struct {
		IsError bool `json:"is_error"`
	}
	return json.Unmarshal([]byte(ptr.From(row.OutputJSON)), &output) == nil && output.IsError
}

// nodeInstance is one execution of a node in one run, as
// store.FirstHandledNodeFailure tells them apart. A row carries one loop level,
// so under nested loops the same iteration of two outer ones is one instance.
type nodeInstance struct {
	runID, workflowID, node, loopNodeID string
	loopIteration                       int64
}

func instanceOf(row *core.StepExecution) nodeInstance {
	key := nodeInstance{runID: ptr.From(row.RunID), workflowID: row.WorkflowID,
		node: ptr.From(row.NodePath), loopNodeID: ptr.From(row.LoopNodeID), loopIteration: -1}
	if row.NodePath == nil {
		key.node = row.StepID
	}
	if row.LoopIteration != nil {
		key.loopIteration = *row.LoopIteration
	}
	return key
}

// lastAttempts drops each attempt that a newer one of the same node instance
// superseded: a retry that recovered leaves its failed attempts recorded. Rows
// arrive newest first. A skip is not an attempt, so it supersedes nothing.
func lastAttempts(rows []*core.StepExecution) []*core.StepExecution {
	seen := make(map[nodeInstance]bool, len(rows))
	out := make([]*core.StepExecution, 0, len(rows))
	for _, row := range rows {
		key := instanceOf(row)
		if seen[key] {
			continue
		}
		seen[key] = row.ActivityName != "SkippedStep"
		out = append(out, row)
	}
	return out
}

// Cause is the newest attempt that can be why a run failed, or nil. Only a node
// instance's last attempt can be (lastAttempts). Of those it passes over one
// that only reported is_error (onlyReportedError), so a run that failed
// elsewhere is not blamed on an error it had already handled. What it passes
// over takes none of the text budget from the attempt that did fail the run.
func Cause(rows []*core.StepExecution) *pb.RunNodeExecution {
	// In this order: a last attempt that only reported is_error still
	// supersedes the failed one before it.
	for _, node := range Nodes(slices.DeleteFunc(lastAttempts(rows), onlyReportedError)) {
		if node.Status == "failed" {
			return node
		}
	}
	return nil
}

// Failure describes Cause, using precisely the projection a user sees. It is
// safe to persist as a fallback assistant message.
func Failure(rows []*core.StepExecution) string {
	node := Cause(rows)
	if node == nil {
		return ""
	}
	id := node.NodePath
	if id == "" {
		id = node.NodeId
	}
	return fmt.Sprintf("Node %s failed: %s", logging.RedactText(id), node.Error)
}

// ErrorText is a bounded, log-redacted error for failures before any node ran.
func ErrorText(text string) string { return bounded(text, 4096, TailLines) }
