package codemod

import (
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

const (
	apkFix       = "dockerfile-apk-upgrade"
	apkTwoLines  = apkUpgradeArg + "\n" + apkUpgradeRun + "\n"
	apkInstall   = "RUN apk --no-cache add ca-certificates tzdata\n"
	apkCombined  = "RUN apk --no-cache upgrade && apk --no-cache add ca-certificates tzdata\n"
	apkProdFrom  = "FROM alpine:3.24 AS production\n"
	apkForgeArgs = "FROM golang:1.26-alpine AS builder\nARG FORGE_VERSION=dev\nRUN apk add --no-cache git\n\n"
)

// apkTemplateNote is the comment and ARG today's template has above the
// upgrade in each runtime stage.
var apkTemplateNote = regexp.MustCompile(`(?m)^# A published base trails .*\n(?:#.*\n)*ARG FORGE_DATE=unknown\n`)

func renderedDockerfile(t *testing.T) string {
	t.Helper()
	out, err := templates.ProjectTemplates().Render("Dockerfile.tmpl", struct {
		Name, GoVersion, DockerBuilderGoVersion, VersionVar string
		Binaries                                            []struct{ Dir string }
	}{"demo", "1.26", "1.26", "", []struct{ Dir string }{{"demo"}, {"worker"}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// releasedDockerfile is today's render with the upgrade reverted: the
// Dockerfile v1.40.0 to v1.54.0 scaffolded.
func releasedDockerfile(t *testing.T) string {
	t.Helper()
	now := renderedDockerfile(t)
	if notes, runs := len(apkTemplateNote.FindAllString(now, -1)), strings.Count(now, apkCombined); notes != 3 || runs != 3 {
		t.Fatalf("the template has %d upgrade notes and %d upgrade lines, want 3 of each: it changed, update the codemod", notes, runs)
	}
	return strings.ReplaceAll(apkTemplateNote.ReplaceAllString(now, ""), apkCombined, apkInstall)
}

// withUpgrade is src with the two lines below the FROM of each named stage.
func withUpgrade(t *testing.T, src string, stages ...string) string {
	t.Helper()
	for _, s := range stages {
		from := "FROM alpine:3.24 AS " + s + "\n"
		src = oldify(t, src, from, from+apkTwoLines)
	}
	return src
}

func TestTemplateFix_DockerfileAPKUpgrade(t *testing.T) {
	t.Parallel()
	released := releasedDockerfile(t)
	fixed := withUpgrade(t, released, "debug", "cover", "production")

	t.Run("as scaffolded", func(t *testing.T) {
		t.Parallel()
		assertConverges(t, apkFix, "Dockerfile", released, fixed)
	})

	// The fix adds two lines and nothing else, so it does not restore the
	// template's own spelling (a comment, ARG FORGE_DATE=unknown, one RUN).
	// What the two build is the same, instruction for instruction.
	t.Run("builds what today's template builds", func(t *testing.T) {
		t.Parallel()
		comment := regexp.MustCompile(`(?m)^#.*\n`)
		now := apkTemplateNote.ReplaceAllString(renderedDockerfile(t), apkUpgradeArg+"\n")
		now = strings.ReplaceAll(now, apkCombined, apkUpgradeRun+"\n"+apkInstall)
		want := comment.ReplaceAllString(now, "")
		// The template keeps a blank line below FROM; the fix goes above it.
		want = strings.ReplaceAll(want, "\n\n"+apkTwoLines, "\n"+apkTwoLines+"\n")
		if got := comment.ReplaceAllString(fixed, ""); got != want {
			t.Errorf("the fix and the template differ: %s", firstDiff(got, want))
		}
	})

	t.Run("edited", func(t *testing.T) {
		t.Parallel()
		edit := strings.NewReplacer(
			apkProdFrom, "FROM --platform=linux/amd64 alpine:3.21 as production\nLABEL team=\"shop\"\n",
			"EXPOSE 8080 2345\n", "EXPOSE 8080 2345 9090\n")
		old := edit.Replace(released)
		want := withUpgrade(t, old, "debug", "cover")
		want = oldify(t, want, "LABEL team", apkTwoLines+"LABEL team")
		assertConverges(t, apkFix, "Dockerfile", old, want)
	})

	t.Run("CRLF", func(t *testing.T) {
		t.Parallel()
		crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
		assertConverges(t, apkFix, "Dockerfile", crlf(released), crlf(fixed))
	})

	t.Run("one stage has the workaround", func(t *testing.T) {
		t.Parallel()
		assertConverges(t, apkFix, "Dockerfile", withUpgrade(t, released, "production"), fixed)
	})

	t.Run("a stage built from production needs no lines of its own", func(t *testing.T) {
		t.Parallel()
		tail := "\nFROM production AS worker\nCMD [\"worker\"]\n"
		assertConverges(t, apkFix, "Dockerfile", released+tail, fixed+tail)
	})
}

func TestTemplateFix_DockerfileAPKUpgradeLeavesAlone(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"today's template":             renderedDockerfile(t),
		"workaround, one line":         apkForgeArgs + apkProdFrom + apkUpgradeRun + "\n" + apkInstall,
		"upgrade in one RUN":           apkForgeArgs + apkProdFrom + apkCombined,
		"upgrade on a continued line":  apkForgeArgs + apkProdFrom + "RUN set -e; \\\n    # fixes\n    apk update && \\\n\n    apk upgrade --available\n",
		"upgrade whose skip fails":     apkForgeArgs + apkProdFrom + "RUN test -n \"$UPGRADE_PACKAGES\" && apk upgrade\n",
		"upgrade in exec form":         apkForgeArgs + apkProdFrom + "RUN [\"apk\", \"--no-cache\", \"upgrade\"]\n",
		"upgrade in a here-document":   apkForgeArgs + apkProdFrom + "RUN <<EOF\napk -U upgrade\nEOF\n",
		"upgrade in the parent stage":  apkForgeArgs + "FROM alpine:3.24 AS base\n" + apkUpgradeRun + "\nFROM base AS production\n",
		"not an Alpine base":           apkForgeArgs + "FROM gcr.io/distroless/static-debian12 AS production\n",
		"not forge's Dockerfile":       "FROM golang:1.26-alpine AS builder\n" + apkProdFrom + apkInstall,
		"FROM only in a here-document": apkForgeArgs + "FROM debian:12 AS production\nCOPY <<EOF /x\n" + apkProdFrom + "EOF\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			tfWrite(t, dir, "Dockerfile", src)
			if rep := runFix(t, dir, apkFix, true); rep.Changed() || len(rep.Next) != 0 {
				t.Errorf("report = %+v", rep)
			}
			if got := tfRead(t, dir, "Dockerfile"); got != src {
				t.Errorf("the file changed: %s", firstDiff(got, src))
			}
		})
	}
}

func TestTemplateFix_DockerfileAPKUpgradePreservesHeredocs(t *testing.T) {
	t.Parallel()
	for _, instruction := range []string{"COPY", "ADD", "RUN cat", "ONBUILD COPY", "ONBUILD RUN cat"} {
		for _, marker := range []string{"EOF-1", "'EOF-1'", `"EOF-1"`, "-EOF-1"} {
			t.Run(instruction+marker, func(t *testing.T) {
				t.Parallel()
				body := apkProdFrom + "ARG FORGE_DATE\napk upgrade\n"
				doc := instruction + " <<" + marker + " /app/example\n" + body + "EOF-1\n"
				before := apkForgeArgs + doc + apkProdFrom + apkInstall
				want := apkForgeArgs + doc + apkProdFrom + apkTwoLines + apkInstall
				assertConverges(t, apkFix, "Dockerfile", before, want)
			})
		}
	}
}

func TestTemplateFix_DockerfileAPKUpgradeUnrecognizedHeredocs(t *testing.T) {
	t.Parallel()
	for _, doc := range []string{
		"COPY <<EOF.1 /app/example\n" + apkProdFrom + "EOF.1\n",
		"COPY <<'EOF 1' /app/example\n" + apkProdFrom + "EOF 1\n",
		"COPY <<EOF-1 /app/example\n" + apkProdFrom, // unterminated
	} {
		t.Run(doc, func(t *testing.T) {
			t.Parallel()
			src := apkForgeArgs + apkProdFrom + doc
			out, _, next := rewriteDockerfileAPKUpgrade("Dockerfile", []byte(src))
			if out != nil || !strings.Contains(next, apkUpgradeRun) {
				t.Fatalf("out = %q, guidance = %q", out, next)
			}
		})
	}
}

func TestTemplateFix_DockerfileAPKUpgradeCommandLookingData(t *testing.T) {
	t.Parallel()
	for _, run := range []string{
		`printf '%s' 'apk upgrade'`,
		`echo "please run apk upgrade"`,
		`["printf", "%s", "apk upgrade"]`,
		`["echo", "apk", "upgrade"]`,
		`apk add --upgrade curl`,
		`apk --root upgrade add curl`,
		`apk upgrade --help`,
		`apk upgrade --simulate`,
		`apk upgrade curl`,
		`test -f /skip || apk upgrade`,
		`test -n "$UPGRADE_PACKAGES" && apk upgrade; true`,
		`test -f /a && test -f /b && apk upgrade; true`,
		`test -f /skip && exit 0; apk upgrade`,
		`apk upgrade; true`,
		`apk upgrade || true`,
		`apk upgrade | tee /upgrade.log`,
		`apk update && apk upgrade | tee /upgrade.log`,
		`if test -n "$UPGRADE_PACKAGES"; then apk upgrade; fi`,
		`if false; then apk upgrade; fi`,
		`upgrade() { apk upgrade; }`,
		"cat <<EOF\napk upgrade\nEOF",
	} {
		t.Run(run, func(t *testing.T) {
			t.Parallel()
			src := apkForgeArgs + apkProdFrom + "RUN " + run + "\n"
			want := apkForgeArgs + apkProdFrom + apkTwoLines + "RUN " + run + "\n"
			assertConverges(t, apkFix, "Dockerfile", src, want)
		})
	}
}

// ONBUILD RUN upgrades the images built from this one, not this one.
func TestTemplateFix_DockerfileAPKUpgradeOnbuild(t *testing.T) {
	t.Parallel()
	const onbuild = "ONBUILD RUN apk upgrade\n"
	assertConverges(t, apkFix, "Dockerfile", apkForgeArgs+apkProdFrom+onbuild, apkForgeArgs+apkProdFrom+apkTwoLines+onbuild)
}

// An image forge cannot place the lines in is named with the lines and where
// they go, and its stage stays as it is.
func TestTemplateFix_DockerfileAPKUpgradeNamesWhatItCannotPlace(t *testing.T) {
	t.Parallel()
	for name, from := range map[string]string{
		"renamed stage":       "FROM alpine:3.24 AS runtime",
		"unnamed stage":       "FROM alpine:3.24",
		"another Alpine base": "FROM node:22-alpine AS production",
		"pinned digest":       "FROM alpine:3.24@sha256:0123 AS production",
		"base from an ARG":    "FROM alpine:${ALPINE} AS production",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			src := oldify(t, releasedDockerfile(t), apkProdFrom, from+"\n")
			tfWrite(t, dir, "Dockerfile", src)
			for range 2 { // the note stays until the lines are there
				rep := runFix(t, dir, apkFix, true)
				if len(rep.Next) != 1 || !strings.HasPrefix(rep.Next[0], "Dockerfile: ") {
					t.Fatalf("report = %+v", rep)
				}
				for _, want := range []string{"`" + apkUpgradeArg + "`", "`" + apkUpgradeRun + "`", "directly below `" + from + "`"} {
					if !strings.Contains(rep.Next[0], want) {
						t.Errorf("the note lacks %s: %s", want, rep.Next[0])
					}
				}
			}
			if got, want := tfRead(t, dir, "Dockerfile"), withUpgrade(t, src, "debug", "cover"); got != want {
				t.Errorf("the other stages: %s", firstDiff(got, want))
			}
			// Following the note settles it.
			tfWrite(t, dir, "Dockerfile", oldify(t, tfRead(t, dir, "Dockerfile"), from+"\n", from+"\n"+apkTwoLines))
			if rep := runFix(t, dir, apkFix, true); rep.Changed() || len(rep.Next) != 0 {
				t.Errorf("after adding the lines: %+v", rep)
			}
		})
	}
}
