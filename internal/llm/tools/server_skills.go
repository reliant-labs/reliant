// Copyright (c) 2026 Reliant Labs
package tools

import (
	"log/slog"
	"slices"
	"sync"

	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/skills/catalog"
)

// serverSkills are the skills the server adds to a run that can use a tool
// they teach. They are about server tools, so they come from the server: a run
// has them with no machine or an older daemon, and a caller without the tools
// is never told of them.
var serverSkills = []struct{ path, tool string }{
	{path: "tasks", tool: ToolListWork},
}

var serverSkill = sync.OnceValues(func() (map[string]projectconfig.StoredSkill, error) {
	out := make(map[string]projectconfig.StoredSkill, len(serverSkills))
	for _, s := range serverSkills {
		def, err := catalog.ServerSkill(s.path)
		if err != nil {
			return nil, err
		}
		out[s.path] = projectconfig.StoredSkill{
			SkillPath: def.SkillPath, Name: def.Name, Description: def.Description,
			Scope: string(def.Scope), Body: def.Body, Keywords: def.Keywords, Metadata: def.Metadata,
		}
	}
	return out, nil
})

// WithServerSkills is skills plus the server's own that caps can use. A
// project's skill of the same path is kept instead. skills is not changed.
func WithServerSkills(skills []projectconfig.StoredSkill, caps *Capabilities) []projectconfig.StoredSkill {
	out := skills
	for _, s := range serverSkills {
		own := slices.ContainsFunc(skills, func(have projectconfig.StoredSkill) bool { return have.SkillPath == s.path })
		if own || caps == nil || !caps.CanLoad(s.tool) {
			continue
		}
		all, err := serverSkill()
		if err != nil {
			slog.Error("server skills cannot be read", "error", err)
			return skills
		}
		out = append(slices.Clip(out), all[s.path])
	}
	return out
}
