package templates_test

import (
	"strings"
	"testing"
)

// The React Native recipe counts every launch as a session, the healthy ones
// too. Setting session.id on the resource sends nothing by itself, and the
// recipe's other records are errors: without a record on every launch the
// denominator holds only the launches that failed, and crash-free sessions
// read as if every session crashed.
func TestReactNativeSkillCountsHealthyLaunches(t *testing.T) {
	t.Parallel()
	body := shippedSkills(t)["forge/observability/instrument/react-native/SKILL.md"]
	start := strings.Index(body, "```ts\nimport")
	if start < 0 {
		t.Fatal("react-native skill lost its Tier 1 snippet")
	}
	snippet := body[start : start+strings.Index(body[start+3:], "```")+3]
	if !strings.Contains(snippet, `import { flush, log, logError, resource } from "./telemetry";`) {
		t.Error("the snippet must import log, to send the session-start record")
	}
	session := strings.Index(snippet, `resource["session.id"] =`)
	record := strings.Index(snippet, `log("INFO", "session start", { "event.name": "session.start" });`)
	handler := strings.Index(snippet, "ErrorUtils.setGlobalHandler")
	if session < 0 || record < session || handler < record {
		t.Fatalf("the snippet must send an INFO session-start record right after setting session.id, before any error can: session %d, record %d, handler %d", session, record, handler)
	}
	if !strings.Contains(snippet[record:handler], "void flush(ENDPOINT, {});") {
		t.Error("the session-start record must be flushed at launch, not only when an error comes")
	}
	// With native SDKs beside it, the layers must share the session id.
	if !strings.Contains(body, "same\n`session.id`") {
		t.Error("the native section must say every layer sends the same session.id")
	}
}
