package codemod

import (
	"bytes"

	"go.yaml.in/yaml/v3"
)

func init() {
	registerTemplateFix(templateFix{
		name: "forwarder-credential-owner", version: "v1.34.0",
		short:      "Run the local forwarder as the host credential owner",
		long:       "Give the local forwarder the host UID/GID supplied by forge so export credentials can remain private.",
		candidates: globCandidates("docker-compose.yml"),
		rewrite:    rewriteForwarderCredentialOwner,
	})
}

func rewriteForwarderCredentialOwner(_ string, src []byte) ([]byte, string, string) {
	const reconcile = "set otel-forwarder.user to ${FORGE_OTEL_USER:-10001:10001} so it can read private export credentials"
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		if bytes.Contains(src, []byte("otel-forwarder:")) {
			return nil, "", reconcile
		}
		return nil, "", ""
	}
	if len(doc.Content) > 0 {
		_, services := yamlChild(doc.Content[0], "services")
		_, forwarder := yamlChild(services, "otel-forwarder")
		if _, user := yamlChild(forwarder, "user"); user != nil {
			if user.Kind == yaml.ScalarNode && user.Value == "${FORGE_OTEL_USER:-10001:10001}" {
				return nil, "", ""
			}
			return nil, "", reconcile
		}
	}
	old := []byte("  otel-forwarder:\n    image:")
	if !bytes.Contains(src, old) {
		if bytes.Contains(src, []byte("  otel-forwarder:")) && !bytes.Contains(src, []byte("FORGE_OTEL_USER")) {
			return nil, "", "set otel-forwarder.user to ${FORGE_OTEL_USER:-10001:10001} so it can read private export credentials"
		}
		return nil, "", ""
	}
	return bytes.Replace(src, old, []byte("  otel-forwarder:\n    # forge supplies the host owner's UID/GID so only it can read export secrets.\n    user: \"${FORGE_OTEL_USER:-10001:10001}\"\n    image:"), 1), "run the forwarder as the credential owner", ""
}
