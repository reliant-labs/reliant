// Copyright (c) 2025 Reliant Labs
package tools

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type ShellOutputParams struct {
	ProcessID string `json:"process_id" jsonschema:"required,description=The ID of the background process to get output from"`

	// Standard pagination
	Offset int `json:"offset,omitempty" jsonschema:"description=Start reading from byte N (default: 0). Can be combined with: limit regex. Cannot be combined with: tail"`
	Limit  int `json:"limit,omitempty" jsonschema:"description=Read up to N bytes (default: 16000). Can be combined with: offset regex. Cannot be combined with: tail"`

	// Tail mode (mutually exclusive with regex)
	Tail int `json:"tail,omitempty" jsonschema:"description=Get last N lines instead of reading from offset. Cannot be combined with: regex regex_case_insensitive regex_context_before regex_context_after offset limit"`

	// Regex filtering
	Regex                string `json:"regex,omitempty" jsonschema:"description=Filter output to lines matching this regex pattern. When set the tool filters first then applies offset/limit to filtered results. Can be combined with: offset limit regex_case_insensitive regex_context_before regex_context_after. Cannot be combined with: tail"`
	RegexCaseInsensitive bool   `json:"regex_case_insensitive,omitempty" jsonschema:"description=Perform case-insensitive regex matching (default: false). Requires: regex. Cannot be combined with: tail"`
	RegexContextBefore   int    `json:"regex_context_before,omitempty" jsonschema:"description=Include N lines before each match like grep -B (default: 0). Requires: regex. Cannot be combined with: tail"`
	RegexContextAfter    int    `json:"regex_context_after,omitempty" jsonschema:"description=Include N lines after each match like grep -C (default: 0). Requires: regex. Cannot be combined with: tail"`
}

type ShellOutputResponseMetadata struct {
	ProcessID      string `json:"process_id"`
	Status         string `json:"status"`
	Command        string `json:"command"`
	HasExited      bool   `json:"has_exited"`
	ExitCode       *int   `json:"exit_code,omitempty"`
	BytesRead      int    `json:"bytes_read"`
	TotalAvailable int    `json:"total_available"`
	HasMore        bool   `json:"has_more"`
	NextOffset     int    `json:"next_offset,omitempty"`

	// Filter metadata (when regex is used)
	FilterApplied     bool   `json:"filter_applied,omitempty"`
	FilterPattern     string `json:"filter_pattern,omitempty"`
	TotalMatches      int    `json:"total_matches,omitempty"`
	MatchesInResponse int    `json:"matches_in_response,omitempty"`
	OriginalTotalSize int    `json:"original_total_size,omitempty"`
}

type shellOutputTool struct{}

const (
	ShellOutputToolName    = "shell_output"
	shellOutputDescription = `Read the stdout and stderr of a background process (started with run_in_background), with pagination and regex filtering. Any process in the current workspace, whichever chat started it. Output is never cleared by reading; the result says whether the process is still running, and its exit code once it has finished.

Three modes; combining across them errors:
- Pagination (default): offset (byte, default 0) + limit (bytes, default 16000).
- Tail: tail=N for the last N lines; alone.
- Regex: regex filters lines FIRST, then offset/limit page the matches. Add
  regex_case_insensitive, regex_context_before/after (like grep -B/-A); those need regex.

e.g. shell_output(process_id="<id>", tail=100), or regex="ERROR|FATAL", regex_context_after=3.
The response metadata carries has_more, next_offset (where the next chunk starts),
total_available, and with a regex filter_applied, total_matches and matches_in_response.
To wait for a process to finish, use shell_wait, not a polling loop.`
)

func NewShellOutputTool() Tool {
	tool := &shellOutputTool{}
	return NewToolWrapper[ShellOutputParams, ToolResponse](tool)
}

func (b *shellOutputTool) Name() string {
	return ShellOutputToolName
}

func (b *shellOutputTool) Description() string {
	return shellOutputDescription
}

func (b *shellOutputTool) RequiresPermission(params ShellOutputParams) (bool, error) {
	// shell_output tool doesn't require permissions as it's read-only
	return false, nil
}

func (b *shellOutputTool) Execute(rctx *rctx.ToolContext, params ShellOutputParams) (ToolResponse, error) {
	if rctx.Daemon == nil {
		return NewTextErrorResponse("command execution requires a connected daemon"), nil
	}

	if params.ProcessID == "" {
		return NewTextErrorResponse("process_id is required"), nil
	}

	// Validate parameter combinations
	if err := validateParams(params); err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}

	// Reading a process's output is using it: not idle, so not reaped.
	touchProcesses(rctx, params.ProcessID)

	// Set default limit
	if params.Limit <= 0 {
		params.Limit = 16000
	}

	// For regex mode with context lines, we need the full output to do context filtering server-side.
	// For simple modes, delegate directly to daemon.
	if params.Regex != "" {
		return b.executeRegexMode(rctx, params)
	}

	// Build daemon output opts for non-regex modes
	opts := &daemon.OutputOpts{
		Offset:    params.Offset,
		Limit:     params.Limit,
		TailLines: params.Tail,
	}

	procOutput, err := rctx.Daemon.GetProcessOutput(rctx.Context, params.ProcessID, opts)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to get output: %v", err)), nil
	}

	output := procOutput.Output
	if output == "" && procOutput.TotalBytes == 0 {
		output = "No output yet"
	}

	// Get process info for status display
	processes, _ := rctx.Daemon.ListProcesses(rctx.Context)
	statusInfo := buildDaemonStatusInfo(params.ProcessID, processes)
	output += statusInfo

	metadata := ShellOutputResponseMetadata{
		ProcessID:      params.ProcessID,
		BytesRead:      len(procOutput.Output),
		TotalAvailable: procOutput.TotalBytes,
		HasMore:        procOutput.HasMore,
		NextOffset:     procOutput.NextOffset,
	}

	// Fill in process status from list
	fillProcessStatus(&metadata, params.ProcessID, processes)

	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

// executeRegexMode handles regex filtering with context lines server-side.
// We fetch the full output from the daemon, then apply regex + context + pagination locally.
func (b *shellOutputTool) executeRegexMode(rctx *rctx.ToolContext, params ShellOutputParams) (ToolResponse, error) {
	// Get all output (no offset/limit/tail from daemon)
	opts := &daemon.OutputOpts{
		Offset: 0,
		Limit:  0, // 0 = no limit, get everything
	}

	procOutput, err := rctx.Daemon.GetProcessOutput(rctx.Context, params.ProcessID, opts)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to get output: %v", err)), nil
	}

	fullOutput := procOutput.Output
	originalTotalSize := len(fullOutput)

	// Get process info for status display
	processes, _ := rctx.Daemon.ListProcesses(rctx.Context)

	// Compile regex
	var re *regexp.Regexp
	if params.RegexCaseInsensitive {
		re, err = regexp.Compile("(?i)" + params.Regex)
	} else {
		re, err = regexp.Compile(params.Regex)
	}

	if err != nil {
		errorOutput := fmt.Sprintf("Invalid regex pattern: %v", err)
		metadata := ShellOutputResponseMetadata{
			ProcessID:         params.ProcessID,
			FilterApplied:     false,
			OriginalTotalSize: originalTotalSize,
		}
		fillProcessStatus(&metadata, params.ProcessID, processes)
		return WithResponseMetadata(NewTextResponse(errorOutput), metadata), nil
	}

	// Split output into lines
	lines := splitIntoLines(fullOutput)

	// Find matching lines
	type matchInfo struct {
		lineNum int
		isMatch bool
	}

	matchedLines := make(map[int]matchInfo)
	totalMatches := 0

	for i, line := range lines {
		if re.MatchString(line) {
			matchedLines[i] = matchInfo{lineNum: i + 1, isMatch: true}
			totalMatches++

			// Add context before
			for j := 1; j <= params.RegexContextBefore; j++ {
				contextIdx := i - j
				if contextIdx >= 0 {
					if _, exists := matchedLines[contextIdx]; !exists {
						matchedLines[contextIdx] = matchInfo{lineNum: contextIdx + 1, isMatch: false}
					}
				}
			}

			// Add context after
			for j := 1; j <= params.RegexContextAfter; j++ {
				contextIdx := i + j
				if contextIdx < len(lines) {
					if _, exists := matchedLines[contextIdx]; !exists {
						matchedLines[contextIdx] = matchInfo{lineNum: contextIdx + 1, isMatch: false}
					}
				}
			}
		}
	}

	// Build filtered output with line numbers
	var filteredLines []string
	if len(matchedLines) > 0 {
		// Get sorted line indices
		indices := make([]int, 0, len(matchedLines))
		for idx := range matchedLines {
			indices = append(indices, idx)
		}
		// Simple bubble sort
		for i := 0; i < len(indices); i++ {
			for j := i + 1; j < len(indices); j++ {
				if indices[i] > indices[j] {
					indices[i], indices[j] = indices[j], indices[i]
				}
			}
		}

		for _, idx := range indices {
			info := matchedLines[idx]
			prefix := " "
			if info.isMatch {
				prefix = ">"
			}
			line := strings.TrimSuffix(lines[idx], "\n")
			filteredLines = append(filteredLines, fmt.Sprintf("%s Line %d: %s", prefix, info.lineNum, line))
		}
	}

	filteredOutput := strings.Join(filteredLines, "\n")
	if filteredOutput != "" {
		filteredOutput += "\n"
	}

	// Add filter summary
	filterSummary := fmt.Sprintf("\n=== FILTER INFO ===\nPattern: %s\nCase Insensitive: %v\nTotal Matches: %d\nContext Before: %d\nContext After: %d\nOriginal Output Size: %d bytes\n",
		params.Regex, params.RegexCaseInsensitive, totalMatches, params.RegexContextBefore, params.RegexContextAfter, originalTotalSize)

	filteredOutput += filterSummary

	// Now apply offset/limit to filtered output
	filteredTotalSize := len(filteredOutput)
	var output string
	bytesRead := 0
	nextOffset := 0
	matchesInResponse := totalMatches

	if params.Offset >= filteredTotalSize {
		if filteredTotalSize == 0 {
			output = "No matches found\n" + filterSummary
			matchesInResponse = 0
		} else {
			output = "No more filtered output available (offset exceeds total size)"
		}
	} else {
		endPos := params.Offset + params.Limit
		if endPos > filteredTotalSize {
			endPos = filteredTotalSize
		}
		output = filteredOutput[params.Offset:endPos]
		bytesRead = endPos - params.Offset
		if endPos < filteredTotalSize {
			nextOffset = endPos
		}

		// Count matches in this chunk
		if params.Offset > 0 || endPos < filteredTotalSize {
			matchesInResponse = strings.Count(output, ">")
		}
	}

	// Add status info
	statusInfo := buildDaemonStatusInfo(params.ProcessID, processes)
	output += statusInfo

	metadata := ShellOutputResponseMetadata{
		ProcessID:         params.ProcessID,
		BytesRead:         bytesRead,
		TotalAvailable:    filteredTotalSize,
		HasMore:           nextOffset > 0,
		NextOffset:        nextOffset,
		FilterApplied:     true,
		FilterPattern:     params.Regex,
		TotalMatches:      totalMatches,
		MatchesInResponse: matchesInResponse,
		OriginalTotalSize: originalTotalSize,
	}

	fillProcessStatus(&metadata, params.ProcessID, processes)

	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

func splitIntoLines(s string) []string {
	if s == "" {
		return []string{}
	}
	// Preserve line endings by manually splitting
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

// validateParams checks that parameter combinations are valid
func validateParams(params ShellOutputParams) error {
	// Check tail + regex conflict
	if params.Tail > 0 && params.Regex != "" {
		return fmt.Errorf("cannot use both 'tail' and 'regex' parameters together")
	}

	// Check tail + offset conflict
	if params.Tail > 0 && params.Offset > 0 {
		return fmt.Errorf("cannot use both 'tail' and 'offset' parameters together")
	}

	// Check tail + limit conflict
	if params.Tail > 0 && params.Limit > 0 && params.Limit != 50000 { // 50000 is default, so ignore it
		return fmt.Errorf("cannot use both 'tail' and 'limit' parameters together")
	}

	// Check regex context without regex
	if params.Regex == "" {
		if params.RegexCaseInsensitive {
			return fmt.Errorf("'regex_case_insensitive' requires 'regex' parameter")
		}
		if params.RegexContextBefore > 0 {
			return fmt.Errorf("'regex_context_before' requires 'regex' parameter")
		}
		if params.RegexContextAfter > 0 {
			return fmt.Errorf("'regex_context_after' requires 'regex' parameter")
		}
	}

	return nil
}

// buildDaemonStatusInfo creates the status section from daemon process info
func buildDaemonStatusInfo(processID string, processes []*daemon.ProcessInfo) string {
	for _, p := range processes {
		if p.ID == processID {
			statusInfo := fmt.Sprintf("\n\n=== STATUS ===\nProcess ID: %s\nStatus: %s\nCommand: %s",
				p.ID, p.Status, p.Command)
			if p.Status != "running" && p.ExitCode != nil {
				statusInfo += fmt.Sprintf("\nExit Code: %d", *p.ExitCode)
			}
			// Surface the env-aware proxied preview URL for any publicly-bound
			// (0.0.0.0) listening port so the agent posts a reachable link.
			for _, line := range previewURLsForProcess(p) {
				statusInfo += "\n" + line
			}
			return statusInfo
		}
	}
	return fmt.Sprintf("\n\n=== STATUS ===\nProcess ID: %s", processID)
}

// fillProcessStatus fills metadata fields from daemon process list
func fillProcessStatus(metadata *ShellOutputResponseMetadata, processID string, processes []*daemon.ProcessInfo) {
	for _, p := range processes {
		if p.ID == processID {
			metadata.Status = p.Status
			metadata.Command = p.Command
			metadata.HasExited = p.Status != "running"
			metadata.ExitCode = p.ExitCode
			return
		}
	}
}
