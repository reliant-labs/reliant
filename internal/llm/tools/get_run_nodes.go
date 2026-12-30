// Copyright (c) 2025 Reliant Labs
package tools

import (
	"fmt"
	"slices"
	"strings"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
)

// What get_run's text lists of a run's node attempts. An agent that wants the
// state and the last message pays for this list on every call, and all of it
// came to 29 KB for one chat, past MaxOutputSize, so its end was cut off. The
// limits below keep the whole answer under that ceiling. RunDetail.Nodes, the
// workflow step's output, still holds every attempt read.
const (
	getRunDefaultAttempts = 10
	// getRunMaxFailed bounds the failed attempts listed besides the page.
	getRunMaxFailed = 10
	// getRunPageBytes and getRunFailedBytes bound the two lists.
	getRunPageBytes   = 7000
	getRunFailedBytes = 5000
	// getRunTextBytes and getRunFailedTextBytes bound the texts of one listed
	// attempt together, so that long outputs leave room for several attempts.
	// One that failed gets more: its texts are what the list is read for.
	getRunTextBytes       = 450
	getRunFailedTextBytes = 1200
	// getRunWholeBytes bounds the texts of one attempt asked for whole. With
	// the longest failure text beside it the answer still fits MaxOutputSize;
	// the last message does not, so the text leaves that out then.
	getRunWholeBytes = 17000
)

// nodeListing is what get_run's text shows of a run's node attempts: a page of
// the newest and, on the first page, the older ones that failed.
type nodeListing struct {
	nodes      []*pb.RunNodeExecution // every attempt read, newest first
	skip       int
	page       []string // the attempts from skip on
	failed     []string // failed attempts older than the page
	failedLeft int      // failed attempts older than the page and not in failed
}

// listRunNodes picks what to list of nodes, which arrive newest first.
func listRunNodes(nodes []*pb.RunNodeExecution, attempts, skip int, live bool) nodeListing {
	if attempts <= 0 {
		attempts = getRunDefaultAttempts
	}
	l := nodeListing{nodes: nodes, skip: min(max(skip, 0), len(nodes))}
	retries := retriesExpected(nodes, live)
	end := l.skip + min(attempts, rundiagnostics.RecordLimit, len(nodes)-l.skip)
	size := 0
	for i := l.skip; i < end; i++ {
		text := formatRunNode(nodes[i], i, retries[i], attempts == 1)
		if size += len(text); size > getRunPageBytes && len(l.page) > 0 {
			break
		}
		l.page = append(l.page, text)
	}
	if l.skip > 0 || attempts == 1 {
		return l // paging, or one attempt asked for whole
	}
	size = 0
	full := false
	for i := l.next(); i < len(nodes); i++ {
		if !attemptFailed(nodes[i]) {
			continue
		}
		if !full {
			text := formatRunNode(nodes[i], i, retries[i], false)
			size += len(text)
			full = len(l.failed) == getRunMaxFailed || size > getRunFailedBytes && len(l.failed) > 0
			if !full {
				l.failed = append(l.failed, text)
				continue
			}
		}
		l.failedLeft++
	}
	return l
}

// next is the skip that lists the attempts after the page.
func (l nodeListing) next() int { return l.skip + len(l.page) }

// showsFailure reports whether a failed attempt is listed.
func (l nodeListing) showsFailure() bool {
	return len(l.failed) > 0 || slices.ContainsFunc(l.nodes[l.skip:l.next()], attemptFailed)
}

// write writes the listing and says what it left out and how to get it.
// truncated is whether the run has attempts older than those read, failed
// whether the run did.
func (l nodeListing) write(sb *strings.Builder, truncated, failed bool) {
	sb.WriteString("\nNodes (newest attempts first):\n")
	switch {
	case len(l.nodes) == 0 && failed:
		sb.WriteString("None: the run failed before its first node ran (the Failure line says why).\n")
	case len(l.nodes) == 0:
		sb.WriteString("No recorded nodes yet.\n")
	case len(l.page) == 0:
		fmt.Fprintf(sb, "None: only %d attempts can be read, and skip passes them all.\n", len(l.nodes))
	}
	for _, text := range l.page {
		sb.WriteString(text)
	}
	if len(l.failed) > 0 {
		sb.WriteString("Older attempts that failed:\n")
		for _, text := range l.failed {
			sb.WriteString(text)
		}
	}
	if left := len(l.nodes) - l.next() - len(l.failed); left > 0 {
		fmt.Fprintf(sb, "Left out: %d older attempts", left)
		if l.skip == 0 && len(l.page) > 0 && l.failedLeft > 0 {
			fmt.Fprintf(sb, ", %d of them failed", l.failedLeft)
		}
		fmt.Fprintf(sb, ". skip: %d lists the next ones.\n", l.next())
	}
	if truncated {
		fmt.Fprintf(sb, "Older node attempts omitted (response limit): only the newest %d can be read.\n", len(l.nodes))
	}
}

func attemptFailed(n *pb.RunNodeExecution) bool { return n.Status == "failed" }

// retriesExpected marks the attempts, by index, that a retry is expected to
// follow. A node attempt row is written only when the attempt finishes, so in
// a live run the retry of a released attempt has no row: without a line saying
// a retry is expected, the released attempt reads as the node's last word (bug
// report 709aa4d4: a 13-minute reattached deploy read as a lost result). It is
// decided over every attempt read, not over the ones listed: a released
// attempt with a newer one on another page has had its retry.
func retriesExpected(nodes []*pb.RunNodeExecution, live bool) map[int]bool {
	out := map[int]bool{}
	seen := map[string]bool{} // node instances whose newest attempt has passed
	for i, n := range nodes {
		key := n.WorkflowId + "\x00" + runNodeName(n)
		if n.LoopIteration != nil {
			key += fmt.Sprintf("\x00%d", *n.LoopIteration)
		}
		if !seen[key] && live && releasedAttempt(n) {
			out[i] = true
		}
		seen[key] = true
	}
	return out
}

func runNodeName(n *pb.RunNodeExecution) string {
	if n.NodePath != "" {
		return n.NodePath
	}
	return n.NodeId
}

// formatRunNode is one attempt's lines, at index i of the attempts read. Its
// error and output are cut to getRunTextBytes, or getRunFailedTextBytes if it
// failed, and when whole to getRunWholeBytes, the start of stdout first.
func formatRunNode(n *pb.RunNodeExecution, i int, retryExpected, whole bool) string {
	var sb strings.Builder
	id := runNodeName(n)
	if retryExpected {
		// Only what the rows establish: the attempt was released and the
		// run is live, so a retry is expected. Whether it has started,
		// reattached, or its command still runs is not recorded until
		// the retry finishes, so this line never claims it.
		fmt.Fprintf(&sb, "- %s [retry expected] (workflow %s, attempt %d: attempt %d was released before its command's result came back and no newer attempt is recorded; whether the retry has started, reattached to the command, or the command is still running is unknown until that attempt finishes)\n",
			id, n.WorkflowId, n.Attempt+1, n.Attempt)
	}
	fmt.Fprintf(&sb, "- %s [%s] (workflow %s, attempt %d", id, n.Status, n.WorkflowId, n.Attempt)
	if n.LoopIteration != nil {
		fmt.Fprintf(&sb, ", iteration %d", *n.LoopIteration)
	}
	if n.DurationMs != nil {
		fmt.Fprintf(&sb, ", %d ms", *n.DurationMs)
	}
	if n.ExitCode != nil {
		fmt.Fprintf(&sb, ", exit %d", *n.ExitCode)
	}
	sb.WriteString(")\n")
	errorText, stdout, stderr := n.Error, n.StdoutTail, n.StderrTail
	if whole {
		stderr = tailBytes(stderr, getRunWholeBytes-len(errorText))
		stdout = tailBytes(stdout, getRunWholeBytes-len(errorText)-len(stderr))
	} else {
		limit := getRunTextBytes
		if attemptFailed(n) {
			limit = getRunFailedTextBytes
		}
		// An error starts with what went wrong; output ends with it. The
		// error also gets the room the outputs leave.
		stdout, stderr = tailBytes(stdout, limit/3), tailBytes(stderr, limit/3)
		errorText = headBytes(errorText, limit-len(stdout)-len(stderr))
	}
	if errorText != "" {
		fmt.Fprintf(&sb, "  Error: %s\n", errorText)
	}
	if stdout != "" {
		fmt.Fprintf(&sb, "  stdout (tail):\n%s\n", stdout)
	}
	if stderr != "" {
		fmt.Fprintf(&sb, "  stderr (tail):\n%s\n", stderr)
	}
	if len(errorText)+len(stdout)+len(stderr) < len(n.Error)+len(n.StdoutTail)+len(n.StderrTail) {
		if whole {
			sb.WriteString("  Cut: only the end of its output fits in one answer.\n")
		} else {
			fmt.Fprintf(&sb, "  Cut. attempts: 1, skip: %d shows it whole.\n", i)
		}
	}
	return sb.String()
}
