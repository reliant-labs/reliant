package codemod

import (
	"bytes"

	"github.com/reliant-labs/forge/internal/releasekey"
	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_airwatch.go — give the lines Air prints before it starts an app
// INFO severity in the local collector, in a project whose
// deploy/observability/otel-collector.yaml an earlier forge wrote.

func init() {
	registerTemplateFix(templateFix{
		name:    "otel-collector-air-watch",
		version: releasekey.Next,
		short:   "Stop the local ClickStack counting Air's \"watching <directory>\" lines as application errors",
		long: `Mark Air's startup lines as INFO in deploy/observability/otel-collector.yaml.

Air prints "watching <directory>" for each directory before it starts an app.
Those lines carry no severity, so ClickStack inferred one from the path:
"watching docs/runbooks/alerts" was counted as an error of the app.

This adds two operators to the filelog/forge receiver, after the line that
includes logs-preserve.yaml. A collector without that line is listed.`,
		candidates: globCandidates("deploy/observability/otel-collector.yaml"),
		ready:      templateContains(templates.ProjectTemplates(), "otel-collector.yaml.tmpl", airWatchOperators),
		tier2:      true,
		rewrite:    rewriteAirWatchSeverity,
	})
}

const (
	// airWatchAnchor is the operator the new ones follow.
	airWatchAnchor = "      - ${file:/var/log/forge/.telemetry/logs-preserve.yaml}\n"

	airWatchOperators = "      # Air lists the directories it watches before starting the app. Mark\n" +
		"      # these plain-text lines as info before ClickStack infers a severity\n" +
		"      # from the path (for example, \"watching docs/runbooks/alerts\").\n" +
		"      - type: regex_parser\n" +
		"        id: forge_air_watch\n" +
		"        if: 'body matches \"^watching .+$\"'\n" +
		"        regex: \"^(?P<air_watch>watching) .+$\"\n" +
		"        on_error: send_quiet\n" +
		"        severity:\n" +
		"          parse_from: attributes.air_watch\n" +
		"          mapping:\n" +
		"            info: [watching]\n" +
		"      - type: remove\n" +
		"        id: forge_air_watch_cleanup\n" +
		"        if: \"attributes.air_watch != nil\"\n" +
		"        field: attributes.air_watch\n"
)

func rewriteAirWatchSeverity(_ string, src []byte) (out []byte, note, next string) {
	switch {
	case bytes.Contains(src, []byte("id: forge_air_watch\n")):
		return nil, "", ""
	case bytes.Contains(src, []byte(airWatchAnchor)):
		out = bytes.Replace(src, []byte(airWatchAnchor), []byte(airWatchAnchor+airWatchOperators), 1)
		return out, "mark Air's \"watching <directory>\" lines as INFO", ""
	case bytes.Contains(src, []byte("  filelog/forge:\n")):
		return nil, "", "the filelog/forge receiver does not include logs-preserve.yaml; add these operators before its json_parser:\n" + airWatchOperators
	}
	return nil, "", ""
}
