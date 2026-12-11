package wfyaml

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"
)

// unmarshalWorkflowSecrets reads the top-level `secrets:` block:
//
//	secrets:
//	  TRADER_KEY:
//	    environment: trader/staging   # or "{{ inputs.trader_env }}"
//	  CP_READ:
//	    environment: reliant/prod
//	    mint:                         # the control plane mints and rotates it
//	      access_token: {scopes: [obs:read], ttl: 30d}
//	      hosts: [api.reliantlabs.io]
//	  ATTIO_KEY:
//	    environment: reliant/prod
//	    request: {kind: provide, hosts: [api.attio.com], reason: CRM sync}
//
// A step then writes {{ secrets.TRADER_KEY }}; the declaration says where that
// secret lives. The placeholder is not CEL: the runtime leaves it literal in
// workflow state and resolves it inside the step's activity. mint: and
// request: say how the workflow asks for the secret when it does not have it
// yet (validation judges what they say; this reads their shape).
func unmarshalWorkflowSecrets(node *yaml.Node) (map[string]*reliantv1.SecretDeclaration, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("secrets must be a mapping of secret name to {environment: ...}")
	}
	out := make(map[string]*reliantv1.SecretDeclaration, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, val := node.Content[i].Value, node.Content[i+1]
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("secrets.%s is declared twice", name)
		}
		if val.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("secrets.%s must be a mapping with an environment", name)
		}
		decl := &reliantv1.SecretDeclaration{}
		for j := 0; j+1 < len(val.Content); j += 2 {
			switch key := val.Content[j].Value; key {
			case "environment":
				env, err := unmarshalCelString(val.Content[j+1])
				if err != nil {
					return nil, fmt.Errorf("secrets.%s.environment: %w", name, err)
				}
				decl.Environment = env
			case "mint":
				m, err := unmarshalSecretMint(name, val.Content[j+1])
				if err != nil {
					return nil, err
				}
				decl.Mint = m
			case "request":
				r, err := unmarshalSecretRequest(name, val.Content[j+1])
				if err != nil {
					return nil, err
				}
				decl.Request = r
			default:
				return nil, unknownField(key, "unknown field %q in secrets.%s (environment, mint, request)", key, name)
			}
		}
		out[name] = decl
	}
	return out, nil
}

func marshalWorkflowSecrets(secrets map[string]*reliantv1.SecretDeclaration) (*yaml.Node, error) {
	if len(secrets) == 0 {
		return nil, nil
	}
	m := &yaml.Node{Kind: yaml.MappingNode}
	names := make([]string, 0, len(secrets))
	for name := range secrets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := &yaml.Node{Kind: yaml.MappingNode}
		if env := secrets[name].GetEnvironment(); env != nil {
			en, err := marshalCelString(env)
			if err != nil {
				return nil, err
			}
			if en != nil {
				entry.Content = append(entry.Content, scalarNode("environment", ""), en)
			}
		}
		if mint := secrets[name].GetMint(); mint != nil {
			entry.Content = append(entry.Content, scalarNode("mint", ""), marshalSecretMint(mint))
		}
		if req := secrets[name].GetRequest(); req != nil {
			entry.Content = append(entry.Content, scalarNode("request", ""), marshalSecretRequest(req))
		}
		m.Content = append(m.Content, scalarNode(name, ""), entry)
	}
	return m, nil
}

// secretTTL is a minted token's lifetime as YAML writes it: whole days, "30d".
var secretTTL = regexp.MustCompile(`^([0-9]{1,4})d$`)

func unmarshalSecretMint(name string, node *yaml.Node) (*reliantv1.SecretDeclarationMint, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("secrets.%s.mint must be a mapping with an access_token", name)
	}
	out := &reliantv1.SecretDeclarationMint{}
	for j := 0; j+1 < len(node.Content); j += 2 {
		key, val := node.Content[j].Value, node.Content[j+1]
		var err error
		switch key {
		case "access_token":
			out.AccessToken, err = unmarshalSecretAccessToken(name, val)
		case "hosts":
			out.Hosts, err = secretStringList(name, "mint.hosts", val)
		case "reason":
			out.Reason, err = secretScalar(name, "mint.reason", val)
		default:
			return nil, unknownField(key, "unknown field %q in secrets.%s.mint (access_token, hosts, reason)", key, name)
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func unmarshalSecretAccessToken(name string, node *yaml.Node) (*reliantv1.SecretDeclarationAccessToken, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("secrets.%s.mint.access_token must be a mapping with scopes", name)
	}
	out := &reliantv1.SecretDeclarationAccessToken{}
	for j := 0; j+1 < len(node.Content); j += 2 {
		key, val := node.Content[j].Value, node.Content[j+1]
		switch key {
		case "scopes":
			scopes, err := secretStringList(name, "mint.access_token.scopes", val)
			if err != nil {
				return nil, err
			}
			out.Scopes = scopes
		case "ttl":
			raw, err := secretScalar(name, "mint.access_token.ttl", val)
			if err != nil {
				return nil, err
			}
			m := secretTTL.FindStringSubmatch(raw)
			if m == nil {
				return nil, fmt.Errorf("secrets.%s.mint.access_token.ttl must be whole days, like 30d", name)
			}
			days, _ := strconv.Atoi(m[1])
			out.TtlDays = uint32(days) //nolint:gosec // at most 4 digits
		default:
			return nil, unknownField(key, "unknown field %q in secrets.%s.mint.access_token (scopes, ttl)", key, name)
		}
	}
	return out, nil
}

func unmarshalSecretRequest(name string, node *yaml.Node) (*reliantv1.SecretDeclarationRequest, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("secrets.%s.request must be a mapping with hosts", name)
	}
	out := &reliantv1.SecretDeclarationRequest{}
	for j := 0; j+1 < len(node.Content); j += 2 {
		key, val := node.Content[j].Value, node.Content[j+1]
		var err error
		switch key {
		case "kind":
			out.Kind, err = secretScalar(name, "request.kind", val)
		case "hosts":
			out.Hosts, err = secretStringList(name, "request.hosts", val)
		case "reason":
			out.Reason, err = secretScalar(name, "request.reason", val)
		default:
			return nil, unknownField(key, "unknown field %q in secrets.%s.request (kind, hosts, reason)", key, name)
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// secretScalar is a plain string; an expression is not one (what is asked
// for is fixed by the definition an approver reviews).
func secretScalar(name, field string, node *yaml.Node) (string, error) {
	if node.Kind != yaml.ScalarNode || node.Tag == "!!null" {
		return "", fmt.Errorf("secrets.%s.%s must be a string", name, field)
	}
	return node.Value, nil
}

func secretStringList(name, field string, node *yaml.Node) ([]string, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("secrets.%s.%s must be a list of strings", name, field)
	}
	out := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		v, err := secretScalar(name, field, item)
		if err != nil {
			return nil, fmt.Errorf("secrets.%s.%s must be a list of strings", name, field)
		}
		out = append(out, v)
	}
	return out, nil
}

func marshalSecretMint(m *reliantv1.SecretDeclarationMint) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	if at := m.GetAccessToken(); at != nil {
		tok := &yaml.Node{Kind: yaml.MappingNode}
		if len(at.GetScopes()) > 0 {
			tok.Content = append(tok.Content, scalarNode("scopes", ""), stringSeqNode(at.GetScopes()))
		}
		if at.GetTtlDays() > 0 {
			tok.Content = append(tok.Content, scalarNode("ttl", ""), scalarNode(strconv.FormatUint(uint64(at.GetTtlDays()), 10)+"d", ""))
		}
		n.Content = append(n.Content, scalarNode("access_token", ""), tok)
	}
	if len(m.GetHosts()) > 0 {
		n.Content = append(n.Content, scalarNode("hosts", ""), stringSeqNode(m.GetHosts()))
	}
	if m.GetReason() != "" {
		n.Content = append(n.Content, scalarNode("reason", ""), scalarNode(m.GetReason(), "!!str"))
	}
	return n
}

func marshalSecretRequest(r *reliantv1.SecretDeclarationRequest) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	if r.GetKind() != "" {
		n.Content = append(n.Content, scalarNode("kind", ""), scalarNode(r.GetKind(), "!!str"))
	}
	if len(r.GetHosts()) > 0 {
		n.Content = append(n.Content, scalarNode("hosts", ""), stringSeqNode(r.GetHosts()))
	}
	if r.GetReason() != "" {
		n.Content = append(n.Content, scalarNode("reason", ""), scalarNode(r.GetReason(), "!!str"))
	}
	return n
}

func stringSeqNode(values []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	for _, v := range values {
		n.Content = append(n.Content, scalarNode(v, "!!str"))
	}
	return n
}

// bindNodeSecretRefs records, on every action node that uses a declared secret,
// which secrets its activity must resolve and where each lives. The refs carry
// names and environment expressions only. An action resolves the secrets its
// credential slots name: an http/request@1 header value and credential.secret.
// No other node resolves any (a run step's command could print it).
//
// A reference to an undeclared name gets no ref here; validation reports it.
// Inline loop and workflow bodies share the root's declarations. A workflow
// loaded by ref is parsed on its own and declares its own secrets.
func bindNodeSecretRefs(wf *reliantv1.Workflow) {
	decls := wf.GetSecrets()
	var walk func(*reliantv1.Workflow)
	walk = func(w *reliantv1.Workflow) {
		if w == nil {
			return
		}
		for _, node := range w.GetNodes() {
			node.SecretRefs = nil
			var names []string
			if args := node.GetAction(); args != nil {
				set := map[string]bool{}
				for _, n := range stepsecrets.AuthoredNamesInValue(args.GetWith()["headers"]) {
					set[n] = true
				}
				if c := args.GetCredential(); c != nil && c.GetSecret() != "" {
					set[c.GetSecret()] = true
				}
				for n := range set {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				d, ok := decls[name]
				if !ok || d.GetEnvironment() == nil {
					continue
				}
				node.SecretRefs = append(node.SecretRefs, &reliantv1.NodeSecretRef{
					Name:        name,
					Environment: proto.Clone(d.GetEnvironment()).(*reliantv1.CelString),
				})
			}
			walk(node.GetWorkflow().GetInline())
			walk(node.GetLoop().GetInline())
		}
		walk(w.GetOnFailure())
		walk(w.GetFinally())
	}
	walk(wf)
}
