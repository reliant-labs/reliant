package cluster

// The preflight's Secret checks in declared mode (PreflightOpts.Owners): the
// same references the live checks read a Secret for, judged by owner instead
// (secret_owners.go).

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
)

type evidenceLookup func(ctx context.Context, kctx, namespace string) (SecretEvidence, error)

// useOwners puts a run in declared mode when an owner reader is wired: it
// unwires everything that reads a Secret and returns the run's owner lookup,
// else nil.
func (opts *PreflightOpts) useOwners() evidenceLookup {
	if opts.Owners == nil {
		return nil
	}
	opts.Secrets, opts.SecretValues, opts.PullCreds = nil, nil, nil
	return NewSecretEvidenceCache(opts.Owners)
}

// checkSecretsByOwner fans out declared mode's two checks, the manifests'
// references and the declared prerequisites, over the same sets the live
// checks read.
func checkSecretsByOwner(ctx context.Context, lookup evidenceLookup, opts PreflightOpts, refs ManifestRefs, wg *sync.WaitGroup, sink preflightSink) {
	judged := refs
	judged.Secrets = map[ResourceRef]map[string]struct{}{}
	if strings.TrimSpace(opts.Context) != "" {
		judged.Secrets = withoutProvisionedSecrets(refs.Secrets, opts.ProvisionedByDeploy, opts.Namespace)
		checkSecretRefsByOwner(ctx, lookup, keyedResourceCheck{
			wg:       wg,
			refs:     judged.Secrets,
			optional: withoutProvisionedSecrets(refs.OptionalSecrets, opts.ProvisionedByDeploy, opts.Namespace),
			kind:     "Secret",
			out:      sink.result.MissingSecretKeys, sink: sink,
		})
	}
	if len(requiredSecretContexts(opts)) > 0 {
		checkRequiredSecretsByOwner(ctx, lookup, opts, judged, keyedResourceCheck{
			wg: wg, out: sink.result.MissingRequiredSecretKeys, sink: sink,
		})
	}
}

// finishSecretWarnings adds declared mode's value_group notes and orders the
// warnings.
func (r *PreflightResult) finishSecretWarnings(opts PreflightOpts) {
	if opts.Owners != nil && strings.TrimSpace(opts.Context) != "" {
		r.SecretWarnings = append(r.SecretWarnings, declaredByteMatchNotes(opts.RequiredSecrets)...)
	}
	sort.Strings(r.SecretWarnings)
	r.SecretWarnings = slices.Compact(r.SecretWarnings)
}

// checkSecretRefsByOwner is checkKeyedResources for Secrets in declared mode.
// A required key the owner does not write is missing; one nothing proves is a
// warning when the live namespace already references it and blocks when the
// release is the first to.
func checkSecretRefsByOwner(ctx context.Context, lookup evidenceLookup, c keyedResourceCheck) {
	for _, ref := range keyedLookups(c.refs, c.optional) {
		required := c.refs[ref]
		optional := optionalOnlyKeys(c.optional[ref], required)
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			evidence, err := lookup(ctx, ref.Context, ref.Namespace)
			if err != nil {
				if len(required) > 0 {
					c.sink.recordErr(fmt.Errorf("preflight: check Secret %s/%s by its owner in %s: %w", ref.Namespace, ref.Name, ref.Context, err))
				} else {
					c.sink.mu.Lock()
					c.sink.result.OptionalKeyWarnings = append(c.sink.result.OptionalKeyWarnings, fmt.Sprintf(
						"Secret %s: could not be read (%v), so the optional keys %s were not checked",
						ref.subject(c.sink.multiCluster), err, strings.Join(optional, ", ")))
					c.sink.mu.Unlock()
				}
				return
			}
			subject := ref.subject(c.sink.multiCluster)
			var missing, newlyUnproven []string
			var warnings []string
			keys := make([]string, 0, len(required))
			for k := range required {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			// "" beside a named key adds nothing: the key asks that the
			// Secret exists too.
			if len(keys) > 1 && keys[0] == "" {
				keys = keys[1:]
			}
			for _, k := range keys {
				v := evidence.Judge(ref.Name, k)
				switch {
				case v.State == SecretProven:
				case v.State == SecretMissing:
					missing = append(missing, k)
				case evidence.Referenced(ref.Name, k):
					warnings = append(warnings, unverifiedSecretWarning(subject, k, v.Why))
				default:
					newlyUnproven = append(newlyUnproven, secretKeyLabel(k)+" ("+v.Why+")")
				}
			}
			var optionalWarnings []string
			for _, k := range optional {
				if v := evidence.Judge(ref.Name, k); v.State == SecretMissing {
					optionalWarnings = append(optionalWarnings, fmt.Sprintf(
						"Secret %s: optional key %q is absent (%s); the pods that read it start without it", subject, k, v.Why))
				}
			}
			c.sink.mu.Lock()
			defer c.sink.mu.Unlock()
			if len(missing) > 0 {
				c.out[subject] = missing
			}
			if len(newlyUnproven) > 0 {
				c.sink.result.UnverifiedNewSecretKeys[subject] = newlyUnproven
			}
			c.sink.result.SecretWarnings = append(c.sink.result.SecretWarnings, warnings...)
			c.sink.result.OptionalKeyWarnings = append(c.sink.result.OptionalKeyWarnings, optionalWarnings...)
		}()
	}
}

// checkRequiredSecretsByOwner is checkRequiredSecrets in declared mode. A
// declaration is not a reference a release introduces (the same promise is in
// the previous one), so what cannot be proven warns; the manifests' own
// references are judged by checkSecretRefsByOwner, and skipped here.
func checkRequiredSecretsByOwner(ctx context.Context, lookup evidenceLookup, opts PreflightOpts, refs ManifestRefs, c keyedResourceCheck) {
	for _, rs := range opts.RequiredSecrets {
		contexts := dedupeContexts(rs.Contexts)
		if len(contexts) == 0 {
			contexts = requiredSecretContexts(opts)
		}
		for _, kctx := range contexts {
			c.wg.Add(1)
			go func() {
				defer c.wg.Done()
				evidence, err := lookup(ctx, kctx, rs.Namespace)
				if err != nil {
					c.sink.recordErr(fmt.Errorf("preflight: check required Secret %s/%s by its owner in %s: %w", rs.Namespace, rs.Name, kctx, err))
					return
				}
				ref := ResourceRef{Context: kctx, Namespace: rs.Namespace, Name: rs.Name}
				subject := ref.subject(c.sink.multiCluster)
				var missing, warnings []string
				keys := requiredSecretKeys(rs, refs, kctx)
				if len(keys) == 0 {
					keys = []string{""}
				}
				for _, k := range keys {
					v := evidence.Judge(rs.Name, k)
					_, judgedAsRef := refs.Secrets[ref][k]
					switch {
					case v.State == SecretMissing:
						missing = append(missing, k)
					case v.State == SecretUnverified && !judgedAsRef:
						warnings = append(warnings, unverifiedSecretWarning(subject, k, v.Why))
					}
				}
				c.sink.mu.Lock()
				defer c.sink.mu.Unlock()
				if len(missing) > 0 {
					c.out[subject] = missing
				}
				c.sink.result.SecretWarnings = append(c.sink.result.SecretWarnings, warnings...)
			}()
		}
	}
}

func secretKeyLabel(key string) string {
	if key == "" {
		return "(the Secret itself)"
	}
	return key
}

func unverifiedSecretWarning(subject, key, why string) string {
	return fmt.Sprintf("Secret %s %s is unverified: %s (secret_checks = \"declared\" reads no Secret)", subject, secretKeyLabel(key), why)
}

// declaredByteMatchNotes is the value_group compare without reading a value:
// members that read the same store name and version are equal, and nothing
// else can be compared.
func declaredByteMatchNotes(required []RequiredSecret) []string {
	groups := map[string][]RequiredSecret{}
	for _, rs := range required {
		if rs.ValueGroup != "" {
			groups[rs.ValueGroup] = append(groups[rs.ValueGroup], rs)
		}
	}
	var out []string
	for id, members := range groups {
		if len(members) < 2 {
			continue
		}
		var unproven []string
		for _, key := range members[0].Keys {
			first := members[0].StoreReads[key]
			if first == "" || slices.ContainsFunc(members[1:], func(m RequiredSecret) bool { return m.StoreReads[key] != first }) {
				unproven = append(unproven, key)
			}
		}
		if len(unproven) > 0 {
			out = append(out, fmt.Sprintf(
				"value-group %q: not verified for key(s) %s; secret_checks = \"declared\" reads no value, so only members reading the same store name and version are known equal",
				id, strings.Join(unproven, ", ")))
		}
	}
	sort.Strings(out)
	return out
}
