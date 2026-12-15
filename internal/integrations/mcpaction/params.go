// Copyright (c) 2025 Reliant Labs

package mcpaction

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// maxCallAttachmentBytes caps the attachments of one call together, before
// encoding. Each from_attachment param has its own max_bytes (at most 25
// MiB), but an agent may name any number of attachments in one call, and
// every one is held in memory, then again as base64, then in the JSON-RPC
// request, until the vendor answers. One shared budget bounds that: the
// largest one attachment may be, which is also Gmail's limit for a whole
// message. serverclient caps no request (only responses), so this is also
// what bounds the request body: at most ~34 MB of base64, sent within the
// endpoint's timeout (60s by default). A var so tests can shrink it.
var maxCallAttachmentBytes int64 = manifest.McpAttachmentDefaultMaxBytes

// paramRefusal is an argument the agent must fix: the call is answered with
// a tool error, so the agent can recover, and the vendor is never called.
type paramRefusal struct{ msg string }

func (e *paramRefusal) Error() string { return e.msg }

// resolveParams returns args with the tool's mcp.tools.<tool>.params
// overrides applied: what the agent was offered turned back into what the
// vendor takes. args is not modified (it shares its nested values with the
// call's params, which the caller hashes and may keep); a tool without
// overrides gets args back as they are.
//
// A from_attachment override at path P turns every object along P that holds
// the agent's `param` (an attachment id) into one holding the vendor's
// property, P's last name, set to the attachment's bytes, with the filename
// and MIME type siblings filled from the attachment when the agent left them
// empty. A path the call does not reach (an optional array left out, an item
// that is not an object) is skipped: the vendor validates its own input.
//
// A *paramRefusal is the agent's to fix; any other error means the call could
// not be attempted.
func (x *execution) resolveParams(ctx context.Context, overrides map[string]*reliantv1.McpParamOverride, att httpaction.Attachments, args map[string]any) (map[string]any, error) {
	if len(overrides) == 0 {
		return args, nil
	}
	// Sorted, so a call with two problems reports the same one every time.
	paths := make([]string, 0, len(overrides))
	for p := range overrides {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	out, _ := cloneJSON(args).(map[string]any)
	r := &resolver{x: x, att: att, budget: maxCallAttachmentBytes}
	for _, path := range paths {
		src := overrides[path].GetFromAttachment()
		if src == nil {
			continue
		}
		steps, err := manifest.ParseMcpParamPath(path)
		if err != nil {
			// The loader validated the path; a manifest built another way
			// is ours to fix, not the agent's.
			return nil, fmt.Errorf("%s: mcp param override: %w", x.toolName, err)
		}
		if err := r.walk(ctx, out, steps, src, ""); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// resolver applies from_attachment overrides to one call's arguments.
type resolver struct {
	x   *execution
	att httpaction.Attachments
	// budget is what is left of maxCallAttachmentBytes.
	budget int64
}

// walk follows steps from obj, whose place in the arguments is loc (for
// messages), and resolves the attachment at each object the path ends in.
func (r *resolver) walk(ctx context.Context, obj map[string]any, steps []manifest.McpParamStep, src *reliantv1.McpAttachmentParam, loc string) error {
	step := steps[0]
	if len(steps) == 1 {
		return r.resolve(ctx, obj, step.Name, src, loc)
	}
	v, ok := obj[step.Name]
	if !ok {
		return nil
	}
	here := joinLoc(loc, step.Name)
	if !step.Items {
		child, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		return r.walk(ctx, child, steps[1:], src, here)
	}
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	for i, item := range items {
		child, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if err := r.walk(ctx, child, steps[1:], src, here+"["+strconv.Itoa(i)+"]"); err != nil {
			return err
		}
	}
	return nil
}

// resolve replaces obj's attachment id with the vendor property prop.
func (r *resolver) resolve(ctx context.Context, obj map[string]any, prop string, src *reliantv1.McpAttachmentParam, loc string) error {
	param := manifest.McpAttachmentParamName(src)
	raw, ok := obj[param]
	if !ok {
		// Nothing to resolve: an optional attachment left out, or the
		// vendor property sent as is.
		return nil
	}
	provider := r.x.provider
	id, _ := raw.(string)
	if strings.TrimSpace(id) == "" {
		return &paramRefusal{fmt.Sprintf("%s: %s must be an attachment id (a non-empty string), so nothing was sent.",
			provider, joinLoc(loc, param))}
	}
	if v, ok := obj[prop]; param != prop && ok && !isEmpty(v) {
		return &paramRefusal{fmt.Sprintf("%s: %s sets both %s and %s; pass %s, not both, so nothing was sent.",
			provider, orTop(loc), prop, param, param)}
	}
	if r.att == nil {
		// A workflow node or another caller with no chat to read from.
		return &paramRefusal{fmt.Sprintf("%s: attachments can only be sent from a chat; this call has none, so nothing was sent.", provider)}
	}
	limit := manifest.McpAttachmentMaxBytes(src)
	capped := min(limit, r.budget)
	if capped <= 0 {
		// Open reads a cap of 0 as none.
		return &paramRefusal{r.overBudget(id)}
	}
	f, err := r.att.Open(ctx, id, capped)
	if err == nil && int64(len(f.Content)) > capped {
		err = httpaction.ErrAttachmentTooLarge
	}
	switch {
	case errors.Is(err, httpaction.ErrAttachmentNotFound):
		return &paramRefusal{fmt.Sprintf("%s: no attachment %q is available to this call, so nothing was sent. "+
			"Use an attachment id from this conversation: a file the user attached, a file on the machine "+
			"(attach_file turns one into an id), or one a tool saved (gmail__attachment_get, generate_image…).", provider, id)}
	case errors.Is(err, httpaction.ErrAttachmentTooLarge) && capped < limit:
		return &paramRefusal{r.overBudget(id)}
	case errors.Is(err, httpaction.ErrAttachmentTooLarge):
		return &paramRefusal{fmt.Sprintf("%s: attachment %q is larger than the %s MB %s accepts, so nothing was sent.",
			provider, id, megabytes(limit), provider)}
	case err != nil:
		return fmt.Errorf("%s: reading attachment %q: %w", provider, id, err)
	}
	r.budget -= int64(len(f.Content))

	// The bytes go to the vendor and nowhere else: never logged, never in a
	// message.
	obj[prop] = encode(manifest.McpAttachmentEncoding(src), f.Content)
	fillEmpty(obj, src.GetFilename(), f.Filename)
	fillEmpty(obj, src.GetMimeType(), f.MimeType)
	if param != prop {
		delete(obj, param)
	}
	return nil
}

func (r *resolver) overBudget(id string) string {
	return fmt.Sprintf("%s: attachment %q would take the attachments in one call past %s MB, so nothing was sent. "+
		"Send fewer or smaller files.", r.x.provider, id, megabytes(maxCallAttachmentBytes))
}

// fillEmpty sets obj[key] to value when the manifest names key, the agent
// left it empty, and the attachment has a value for it.
func fillEmpty(obj map[string]any, key, value string) {
	if key == "" || value == "" || !isEmpty(obj[key]) {
		return
	}
	obj[key] = value
}

func isEmpty(v any) bool {
	s, isString := v.(string)
	return v == nil || (isString && s == "")
}

func encode(encoding string, b []byte) string {
	if encoding == manifest.McpEncodingBase64URL {
		return base64.URLEncoding.EncodeToString(b)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// megabytes renders n bytes in MiB for a message: 26214400 is "25".
func megabytes(n int64) string {
	return strconv.FormatFloat(float64(n)/(1<<20), 'f', -1, 64)
}

func joinLoc(loc, name string) string {
	if loc == "" {
		return name
	}
	return loc + "." + name
}

func orTop(loc string) string {
	if loc == "" {
		return "the call"
	}
	return loc
}

// cloneJSON copies a decoded JSON value's objects and arrays, so resolving
// one call's arguments never writes through to the params it came from.
func cloneJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = cloneJSON(e)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = cloneJSON(e)
		}
		return out
	default:
		return v
	}
}
