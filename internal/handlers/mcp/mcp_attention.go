package mcp

import (
	"regexp"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// setAttention flags, on a server as ListServers and GetServer show it, an
// install that needs attention (config.MCPAttentionFor), with its fix. scoped
// is the copy shown, from the narrowest scope that has the server; the copies
// it hides in broader scopes matter to Remove, which deletes every one.
//
// A disabled server is not flagged: it does not run, so it can do no harm and
// fail no one. It is flagged once it is enabled again.
func setAttention(server *reliantv1.MCPServer, scoped serverScopeConfig) {
	if !scoped.Config.IsEnabled() {
		return
	}
	rule, rank := projectconfig.MCPAttentionFor(scopedConfigToInternal(scoped.Config))
	if rule == nil {
		return
	}
	attention := &reliantv1.MCPServerAttention{
		Severity: attentionSeverity(rule.Severity),
		Rank:     int32(rank), // #nosec G115 -- rank indexes a short fixed table
		Reason:   rule.Reason,
		Detail:   rule.Detail,
	}
	if entry := replacementEntry(rule); entry != nil {
		attention.Fix = reliantv1.MCPAttentionFix_MCP_ATTENTION_FIX_REPLACE
		attention.Replacement = &entry.Name
		attention.FixNote = rule.ReplaceNote
		switch {
		case requiredSettingsStored(entry, scoped.Config):
			if requiresSettings(entry) {
				attention.FixNote += rule.KeptNote
			}
		default:
			attention.NeedsSetup = true
			attention.FixNote = rule.SetupReplaceNote
			if rule.SetupNote != "" {
				note := rule.SetupNote
				attention.SetupNote = &note
			}
		}
	} else {
		attention.Fix = reliantv1.MCPAttentionFix_MCP_ATTENTION_FIX_REMOVE
		attention.FixNote = removeNote(scoped)
	}
	server.Attention = attention
}

func attentionSeverity(severity projectconfig.MCPAttentionSeverity) reliantv1.MCPAttentionSeverity {
	switch severity {
	case projectconfig.MCPAttentionCritical:
		return reliantv1.MCPAttentionSeverity_MCP_ATTENTION_SEVERITY_CRITICAL
	case projectconfig.MCPAttentionWarning:
		return reliantv1.MCPAttentionSeverity_MCP_ATTENTION_SEVERITY_WARNING
	default:
		return reliantv1.MCPAttentionSeverity_MCP_ATTENTION_SEVERITY_UNSPECIFIED
	}
}

// replacementEntry is the catalog entry that replaces what rule flags, or nil
// when the fix is to remove it.
func replacementEntry(rule *projectconfig.MCPAttentionRule) *projectconfig.RecommendedMCP {
	if rule.Replacement == "" {
		return nil
	}
	catalog, err := recommendedCatalog()
	if err != nil {
		return nil
	}
	for i := range catalog.Recommended {
		if catalog.Recommended[i].Name == rule.Replacement {
			return &catalog.Recommended[i]
		}
	}
	return nil
}

func requiresSettings(entry *projectconfig.RecommendedMCP) bool {
	for _, field := range entry.ConfigFields {
		if field.Required {
			return true
		}
	}
	return false
}

// requiredSettingsStored reports whether cfg stores a value under the key of
// every setting entry requires. Replace sends each one back masked, and
// InstallServer restores it from the same key in the same scope
// (restoreMaskedConfig); a setting with no stored value has to be entered.
func requiredSettingsStored(entry *projectconfig.RecommendedMCP, cfg MCPServerConfig) bool {
	for _, field := range entry.ConfigFields {
		if field.Required && strings.TrimSpace(cfg.Env[field.Key]) == "" {
			return false
		}
	}
	return true
}

// installReplacement is the catalog entry an install of cfg over prev, in the
// same scope, replaces prev with: the replacement of the rule prev is flagged
// under, when cfg runs that entry. Settings' Replace makes exactly that call,
// under the server's own name, which may not be the entry's.
func installReplacement(prev MCPServerConfig, cfg projectconfig.MCPServer) *projectconfig.RecommendedMCP {
	rule, _ := projectconfig.MCPAttentionFor(scopedConfigToInternal(prev))
	if rule == nil {
		return nil
	}
	entry := replacementEntry(rule)
	if entry == nil || !entry.Matches(cfg) {
		return nil
	}
	return entry
}

// credentialKey names an env variable that holds a credential.
var credentialKey = regexp.MustCompile(`(?i)KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL`)

// removeNote is what Remove does to a server shown as scoped: UninstallServer
// deletes it from every scope it is in (removeServerFromAllScopes), hidden
// copies included, and with each copy the credentials it stores.
func removeNote(scoped serverScopeConfig) string {
	copies := append([]serverScopeConfig{scoped}, scoped.Shadowed...)
	inProject, inGlobal := false, false
	saved := map[string]bool{}
	for _, c := range copies {
		if c.Scope == reliantv1.ConfigScope_CONFIG_SCOPE_GLOBAL {
			inGlobal = true
		} else {
			inProject = true
		}
		for key, value := range c.Config.Env {
			if credentialKey.MatchString(key) && storesSecret(value) {
				saved["env:"+key] = true
			}
		}
		for key, value := range c.Config.Headers {
			if storesSecret(value) {
				saved["header:"+strings.ToLower(key)] = true
			}
		}
	}
	return projectconfig.MCPRemoveNote(inProject, inGlobal, len(saved))
}

// storesSecret reports whether a stored value is a secret itself, not empty
// and not only a reference to one in the user's environment.
func storesSecret(value string) bool {
	return strings.TrimSpace(value) != "" && !referenceOnlyValue.MatchString(value)
}
