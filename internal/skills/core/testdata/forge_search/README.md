# forge skill-search parity fixture

`parity.json` pins `SearchSkills` (`../../search.go`) to forge's own `skill
search` scorer (forge `internal/cli/skill.go`, `searchSkillsIn`), which forge
does not export from a `pkg/` package.

- `corpus`: 29 real forge skills: the answers to a sample of the phrase
  inventory in forge's `docs/skills/discoverability.md` (forge#3710), the
  skills that outranked them before it, and three migration notes. Each body
  is the raw SKILL.md (frontmatter included, as forge scores it), cut to 3000
  bytes to keep the fixture small.
- `golden`: for each query, the matches forge's scorer returned over exactly
  that corpus: paths, scores and order.

It was generated at forge `cac8858683` (forge#3710's head) by
`forge_gen_test.go.txt`. To regenerate after forge changes its scorer, copy
that file into a forge checkout as `internal/cli/zz_reliant_parity_gen_test.go`
and run:

```bash
RELIANT_PARITY_OUT=$PWD/parity.json go test ./internal/cli/ -run TestZZGenReliantParityFixture
```

then copy `parity.json` here and port the scorer change to `search.go`.
