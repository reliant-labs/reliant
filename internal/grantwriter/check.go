package grantwriter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/secretaccess"
)

// The report-only check. It reads every env-* policy, and every env-* role on a
// jwt-* mount, and names those that are not something the writer would write.
// It changes nothing.

// Finding is one object that does not match a known shape.
type Finding struct {
	Policy string `json:"policy,omitempty"`
	Role   string `json:"role,omitempty"`
	Reason string `json:"reason"`
}

// Report is the outcome of one check.
type Report struct {
	Policies int       `json:"policies"`
	Roles    int       `json:"roles"`
	Findings []Finding `json:"findings"`
}

// Check reads the store's env-* grants.
func (s *Server) Check(ctx context.Context) (Report, error) {
	report := Report{Findings: []Finding{}}
	if err := s.checkPolicies(ctx, &report); err != nil {
		return report, err
	}
	err := s.checkRoles(ctx, &report)
	return report, err
}

func (s *Server) checkPolicies(ctx context.Context, report *Report) error {
	names, err := s.store.List(ctx, "sys/policies/acl")
	if err != nil {
		return fmt.Errorf("listing policies: %w", err)
	}
	slices.Sort(names)
	for _, name := range names {
		if !strings.HasPrefix(name, "env-") {
			continue
		}
		data, err := s.store.Read(ctx, "sys/policies/acl/"+name)
		if storeStatus(err) == http.StatusNotFound {
			continue // expired or deleted since the listing
		}
		if err != nil {
			return fmt.Errorf("reading policy %s: %w", name, err)
		}
		report.Policies++
		text, _ := data["policy"].(string)
		if err := s.checkShape(text); err != nil {
			report.Findings = append(report.Findings, Finding{Policy: name, Reason: err.Error()})
		}
	}
	return nil
}

func (s *Server) checkRoles(ctx context.Context, report *Report) error {
	mounts, err := s.store.AuthMounts(ctx)
	if err != nil {
		return fmt.Errorf("listing auth mounts: %w", err)
	}
	slices.Sort(mounts)
	for _, mount := range mounts {
		id, isJWT := strings.CutPrefix(mount, secretaccess.MountPrefix)
		// The writer has no access to a reserved mount other than its own.
		if !isJWT || (mount != s.cfg.Layout.ReaderMount && slices.Contains(s.cfg.ReservedClusters, id)) {
			continue
		}
		roles, err := s.store.List(ctx, "auth/"+mount+"/role")
		if err != nil {
			return fmt.Errorf("listing the roles of %s: %w", mount, err)
		}
		for _, name := range roles {
			if err := s.checkRole(ctx, report, mount, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkRole reports an env-* role that carries anything but its own policy.
func (s *Server) checkRole(ctx context.Context, report *Report, mount, name string) error {
	if !strings.HasPrefix(name, "env-") {
		return nil
	}
	data, err := s.store.Read(ctx, "auth/"+mount+"/role/"+name)
	if storeStatus(err) == http.StatusNotFound {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading role %s/%s: %w", mount, name, err)
	}
	report.Roles++
	var policies []string
	for _, field := range []string{"token_policies", "policies"} {
		list, _ := data[field].([]any)
		for _, p := range list {
			policies = append(policies, fmt.Sprint(p))
		}
	}
	slices.Sort(policies)
	if policies = slices.Compact(policies); len(policies) != 1 || policies[0] != name {
		report.Findings = append(report.Findings, Finding{Role: mount + "/" + name,
			Reason: fmt.Sprintf("carries %v, not only its own policy", policies)})
	}
	return nil
}

var (
	ruleForm    = regexp.MustCompile(`path\s+"([^"\\]*)"\s*\{\s*capabilities\s*=\s*\[([^\]]*)\]\s*\}`)
	commentLine = regexp.MustCompile(`(?m)^\s*(#|//).*$`)
)

// parseRules reads a policy made only of path blocks with capabilities. It is
// deliberately strict: anything else in the text is a finding.
func parseRules(text string) (map[string]string, error) {
	text = commentLine.ReplaceAllString(text, "")
	rules := map[string]string{}
	for _, m := range ruleForm.FindAllStringSubmatch(text, -1) {
		var caps []string
		for _, c := range strings.Split(m[2], ",") {
			if c = strings.Trim(strings.TrimSpace(c), `"`); c != "" {
				caps = append(caps, c)
			}
		}
		slices.Sort(caps)
		if _, dup := rules[m[1]]; dup {
			return nil, fmt.Errorf("path %q appears twice", m[1])
		}
		rules[m[1]] = strings.Join(caps, ",")
	}
	if rest := strings.TrimSpace(ruleForm.ReplaceAllString(text, "")); rest != "" || len(rules) == 0 {
		return nil, errors.New("holds something other than path and capabilities blocks")
	}
	return rules, nil
}

// The capability sets of the known shapes, sorted and joined as parseRules does.
const (
	capRead   = "read"
	capList   = "list"
	capDelete = "delete"
	capWrite  = "create,update"
	capMarker = "create,delete,read,update"
)

// shapeRule is one rule taken apart: <kv>/<kind>/tenants/<dir.org>/<dir.env>,
// then "" (the directory), "*" or a secret name.
type shapeRule struct {
	kind, tail, caps string
	dir              Dir
}

// checkShape accepts exact-name reads of one env, a destroy of one env, and a
// copy between envs of two orgs.
func (s *Server) checkShape(text string) error {
	rules, err := parseRules(text)
	if err != nil {
		return err
	}
	var parsed []shapeRule
	for path, caps := range rules {
		r, err := s.splitPath(path)
		if err != nil {
			return err
		}
		r.caps = caps
		parsed = append(parsed, r)
	}
	if isExactReads(parsed) || isDestroy(parsed) || isCopy(parsed) {
		return nil
	}
	return errors.New("grants something no request grants")
}

func (s *Server) splitPath(path string) (shapeRule, error) {
	p := strings.Split(path, "/")
	if (len(p) != 5 && len(p) != 6) || p[0] != s.cfg.Layout.KVMount ||
		(p[1] != "data" && p[1] != "metadata") || p[2] != secretaccess.DefaultRoot {
		return shapeRule{}, fmt.Errorf("path %q is outside the env directories", path)
	}
	r := shapeRule{kind: p[1], dir: Dir{Org: p[3], Env: p[4]}}
	if len(p) == 6 {
		r.tail = p[5]
		if r.tail != "*" && !secretaccess.ValidName(r.tail) {
			return shapeRule{}, fmt.Errorf("path %q ends in neither a secret name nor a single *", path)
		}
	}
	if err := s.tenant(r.dir.Org, r.dir.Env); err != nil {
		return shapeRule{}, fmt.Errorf("path %q: %w", path, err)
	}
	return r, nil
}

func isExactReads(rules []shapeRule) bool {
	return !slices.ContainsFunc(rules, func(r shapeRule) bool {
		return r.kind != "data" || r.caps != capRead || r.tail == "" || r.tail == "*" || r.dir != rules[0].dir
	})
}

func isDestroy(rules []shapeRule) bool {
	if len(rules) != 2 || rules[0].dir != rules[1].dir {
		return false
	}
	want := map[string]string{"": capList, "*": capDelete}
	for _, r := range rules {
		if r.kind != "metadata" || want[r.tail] != r.caps {
			return false
		}
		delete(want, r.tail)
	}
	return true
}

// isCopy checks that every directory is a whole source (list and read) or a
// whole target (list, mark and write), with one org on each side.
func isCopy(rules []shapeRule) bool {
	dirs := map[Dir][]string{}
	for _, r := range rules {
		dirs[r.dir] = append(dirs[r.dir], r.kind+"/"+r.tail+"="+r.caps)
	}
	source := []string{"data/*=" + capRead, "metadata/=" + capList}
	target := []string{"data/*=" + capWrite, "metadata/*=" + capMarker, "metadata/=" + capList}
	var from, to []string // the org of each source and target directory
	for dir, got := range dirs {
		slices.Sort(got)
		switch {
		case slices.Equal(got, source):
			from = append(from, dir.Org)
		case slices.Equal(got, target):
			to = append(to, dir.Org)
		default:
			return false
		}
	}
	slices.Sort(from)
	slices.Sort(to)
	return len(from) > 0 && len(from) == len(to) && from[0] != to[0] &&
		from[0] == from[len(from)-1] && to[0] == to[len(to)-1]
}

// RunChecks runs the check now and then on the configured interval, logging
// each finding, until ctx ends.
func (s *Server) RunChecks(ctx context.Context) {
	interval, _ := s.cfg.checkInterval() // validated by New
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		report, err := s.Check(ctx)
		if err != nil {
			s.log.LogAttrs(ctx, slog.LevelError, "grant check failed", slog.String("error", err.Error()))
		} else {
			for _, f := range report.Findings {
				s.log.LogAttrs(ctx, slog.LevelWarn, "grant check finding",
					slog.String("policy", f.Policy), slog.String("role", f.Role), slog.String("reason", f.Reason))
			}
			s.log.LogAttrs(ctx, slog.LevelInfo, "grant check done", slog.Int("policies", report.Policies),
				slog.Int("roles", report.Roles), slog.Int("findings", len(report.Findings)))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
