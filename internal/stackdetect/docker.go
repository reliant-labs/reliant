package stackdetect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// dockerfileFacts are what a Dockerfile's final stage says about how its
// image runs. It reads three instructions and builds nothing: the Dockerfile
// is never parsed beyond them ("never stand in for another tool").
type dockerfileFacts struct {
	expose  []int
	envPort int
	cmdRaw  string
	base    string
}

var dockerVarRef = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}?`)

// readDockerfile reads the final stage's EXPOSE, ENV PORT and CMD.
func readDockerfile(path string) (dockerfileFacts, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the repo's own Dockerfile
	if err != nil {
		return dockerfileFacts{}, err
	}
	var lines []string
	var cur strings.Builder
	for _, raw := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "#") && cur.Len() == 0 {
			continue
		}
		if strings.HasSuffix(t, "\\") {
			cur.WriteString(strings.TrimSuffix(t, "\\") + " ")
			continue
		}
		cur.WriteString(t)
		if s := strings.TrimSpace(cur.String()); s != "" {
			lines = append(lines, s)
		}
		cur.Reset()
	}
	var facts dockerfileFacts
	vars := map[string]string{}
	for _, l := range lines {
		instr, rest, _ := strings.Cut(l, " ")
		rest = strings.TrimSpace(rest)
		switch strings.ToUpper(instr) {
		case "FROM":
			facts = dockerfileFacts{}
			if fields := strings.Fields(rest); len(fields) > 0 {
				facts.base = fields[0]
			}
		case "ARG", "ENV":
			for k, v := range dockerKV(rest) {
				vars[k] = v
				if strings.EqualFold(instr, "ENV") && k == "PORT" {
					if p, err := strconv.Atoi(expandDockerVars(v, vars)); err == nil {
						facts.envPort = p
					}
				}
			}
		case "EXPOSE":
			for _, f := range strings.Fields(rest) {
				f = strings.SplitN(expandDockerVars(f, vars), "/", 2)[0]
				if p, err := strconv.Atoi(f); err == nil {
					facts.expose = append(facts.expose, p)
				}
			}
		case "CMD":
			facts.cmdRaw = dockerCommand(rest)
		}
	}
	return facts, nil
}

// dockerKV reads `K=V K2="V 2"` or the legacy `K V`.
func dockerKV(rest string) map[string]string {
	out := map[string]string{}
	if !strings.Contains(strings.Fields(rest + " x")[0], "=") {
		k, v, _ := strings.Cut(rest, " ")
		out[k] = strings.Trim(strings.TrimSpace(v), `"'`)
		return out
	}
	for _, f := range shellFields(rest) {
		if k, v, ok := strings.Cut(f, "="); ok {
			out[k] = v
		}
	}
	return out
}

func expandDockerVars(s string, vars map[string]string) string {
	return dockerVarRef.ReplaceAllStringFunc(s, func(m string) string {
		sub := dockerVarRef.FindStringSubmatch(m)
		if v, ok := vars[sub[1]]; ok && v != "" {
			return v
		}
		return sub[2]
	})
}

// dockerCommand is a CMD's command line: the exec form joined with spaces,
// the shell form verbatim.
func dockerCommand(rest string) string {
	if strings.HasPrefix(rest, "[") {
		var argv []string
		if json.Unmarshal([]byte(rest), &argv) == nil {
			return strings.Join(argv, " ")
		}
	}
	return rest
}

// shellFields splits on spaces outside quotes, dropping the quotes.
func shellFields(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	in := false
	for _, r := range s {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '"' || r == '\''):
			quote, in = r, true
		case quote == 0 && r == ' ':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}

var workerLike = regexp.MustCompile(`(?i)worker|celery|sidekiq|rq |bullmq|queue|cron|beat`)

// baseLanguages names the language of a Dockerfile's base image, by the image
// name's leading path element.
var baseLanguages = map[string]string{
	"node": "javascript", "bun": "javascript", "denoland": "typescript", "python": "python", "pypy": "python",
	"ruby": "ruby", "golang": "go", "rust": "rust", "eclipse-temurin": "java", "openjdk": "java", "maven": "java", "gradle": "java",
	"php": "php", "nginx": "", "httpd": "", "caddy": "",
}

func detectDockerfile(s *scan) (Unit, bool, string) {
	if !s.file("Dockerfile") {
		return Unit{}, false, ""
	}
	u := s.unit("Dockerfile", "a Dockerfile", Stack{ID: "docker", Framework: "Docker"})
	u.Build = Build{Kind: BuildDocker, Dockerfile: s.rel("Dockerfile"), Context: s.dir}
	u.Runtime = Runtime{Kind: RuntimeService, Hosted: true}
	u.External = External{Hooks: dockerHooks}
	facts, err := readDockerfile(filepath.Join(s.abs, "Dockerfile"))
	if err != nil {
		return u, true, ""
	}
	if image, _, _ := strings.Cut(strings.TrimPrefix(facts.base, "docker.io/"), ":"); image != "" {
		first, _, _ := strings.Cut(image, "/")
		u.Stack.Language = baseLanguages[strings.ToLower(first)]
	}
	if facts.cmdRaw != "" {
		u.Runtime.Start, u.Runtime.StartSource = facts.cmdRaw, StartDockerfileCmd
	}
	switch {
	case len(facts.expose) > 0:
		u.Runtime.Port, u.Runtime.PortSource = facts.expose[0], PortDockerfileExpose
	case s.dir != "." && workerLike.MatchString(filepath.Base(s.dir)+" "+facts.cmdRaw):
		u.Runtime.Kind = RuntimeWorker
	case facts.envPort > 0:
		u.Runtime.Port, u.Runtime.PortSource = facts.envPort, PortDockerfileEnv
	}
	return u, true, ""
}
