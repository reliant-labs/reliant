package stackdocker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// pythonData is what the Python templates render.
type pythonData struct {
	Label    string
	Image    string
	Manifest string
	CopyAll  bool
	Install  string
	Port     int
	Start    string
}

var (
	pyWSGIRE      = regexp.MustCompile(`(?m)^\s*WSGI_APPLICATION\s*=\s*['"]([\w.]+)\.(\w+)['"]`)
	pyFastAPIRE   = regexp.MustCompile(`(?m)^(\w+)\s*(?::\s*[\w.\[\]]+\s*)?=\s*(?:fastapi\.)?FastAPI\(`)
	pyFlaskRE     = regexp.MustCompile(`(?m)^(\w+)\s*(?::\s*[\w.\[\]]+\s*)?=\s*(?:flask\.)?Flask\(`)
	pyFlaskFactRE = regexp.MustCompile(`(?m)^def (create_app|make_app)\(`)
	pyLocalReqRE  = regexp.MustCompile(`(?m)^\s*(?:-e\s|-r\s|--requirement|\.{1,2}/|file:|\S+\s*@\s*file:)`)
)

func pythonBuilder(id string) func(*input) (any, error) {
	return func(in *input) (any, error) { return buildPython(in, id) }
}

func buildPython(in *input, id string) (any, error) {
	d := &pythonData{Label: in.unit.Stack.Framework, Image: pythonImage, Port: in.resolvePort()}
	deps := map[string]bool{}
	switch {
	case in.exists("requirements.txt"):
		req := in.read("requirements.txt")
		d.Manifest = "requirements.txt"
		d.Install = "pip install -r requirements.txt"
		d.CopyAll = pyLocalReqRE.MatchString(req)
		for _, l := range strings.Split(req, "\n") {
			deps[requirementName(l)] = true
		}
	case in.exists("pyproject.toml"):
		var doc struct {
			Project struct {
				Name         string   `toml:"name"`
				Dependencies []string `toml:"dependencies"`
			} `toml:"project"`
			Tool struct {
				Poetry map[string]any `toml:"poetry"`
			} `toml:"tool"`
		}
		if _, err := toml.Decode(in.read("pyproject.toml"), &doc); err != nil {
			return nil, fmt.Errorf("pyproject.toml does not parse: %w", err)
		}
		if doc.Tool.Poetry != nil && doc.Project.Name == "" {
			return nil, errors.New("a Poetry-only pyproject.toml (no [project] table) is not supported: export requirements.txt, or write a Dockerfile")
		}
		for _, dep := range doc.Project.Dependencies {
			deps[requirementName(dep)] = true
		}
		// `pip install .` builds the project, which reads its source.
		d.CopyAll = true
		d.Install = "pip install ."
		in.assume("pyproject.toml is installed with `pip install .` (the project's own build backend runs on the whole source)")
	case in.exists("Pipfile"):
		return nil, errors.New("a Pipfile-only project is not supported: add requirements.txt (`pipenv requirements > requirements.txt`) or write a Dockerfile")
	case in.exists("setup.py"):
		d.CopyAll = true
		d.Install = "pip install ."
		in.assume("setup.py is installed with `pip install .`")
	default:
		return nil, errors.New("no requirements.txt, pyproject.toml or setup.py: nothing declares the dependencies")
	}

	pipArgs, err := pythonStart(in, d, id, deps)
	if err != nil {
		return nil, err
	}
	sort.Strings(pipArgs)
	if len(pipArgs) > 0 {
		d.Install += " && pip install " + strings.Join(pipArgs, " ")
		if d.Manifest == "" && !d.CopyAll {
			d.CopyAll = true
		}
	}
	return d, nil
}

var requirementNameRE = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)`)

func requirementName(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
		return ""
	}
	m := requirementNameRE.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return strings.ToLower(strings.NewReplacer("_", "-", ".", "-").Replace(m[1]))
}

// djangoWSGIModule is gunicorn's "<module>:<callable>" for the project, from
// settings.py's WSGI_APPLICATION, else the directory that holds wsgi.py.
func djangoWSGIModule(in *input) (string, error) {
	matches, _ := filepath.Glob(filepath.Join(in.dir, "*", "settings.py"))
	for _, m := range matches {
		raw, err := os.ReadFile(m) //nolint:gosec // the repo's own source
		if err != nil {
			continue
		}
		if sub := pyWSGIRE.FindSubmatch(raw); sub != nil {
			return string(sub[1]) + ":" + string(sub[2]), nil
		}
	}
	wsgi, _ := filepath.Glob(filepath.Join(in.dir, "*", "wsgi.py"))
	if len(wsgi) == 1 {
		return filepath.Base(filepath.Dir(wsgi[0])) + ".wsgi:application", nil
	}
	if len(wsgi) > 1 {
		names := make([]string, len(wsgi))
		for i, w := range wsgi {
			names[i] = filepath.Base(filepath.Dir(w))
		}
		return "", fmt.Errorf("several wsgi.py files (%s) and no Procfile `web:` line says which to serve", strings.Join(names, ", "))
	}
	return "", errors.New("no <project>/wsgi.py found and no Procfile `web:` line names the server: add a Procfile `web: gunicorn <project>.wsgi --bind 0.0.0.0:$PORT`")
}

// moduleWith finds the first file of files whose source matches re, and
// returns "<dotted.module>:<var>".
func moduleWith(in *input, re *regexp.Regexp, files ...string) (string, error) {
	for _, f := range files {
		if !in.exists(f) {
			continue
		}
		if m := re.FindStringSubmatch(in.read(f)); m != nil {
			mod := strings.ReplaceAll(strings.TrimSuffix(f, ".py"), "/", ".")
			return mod + ":" + m[1], nil
		}
	}
	return "", errors.New("not found")
}

func flaskTarget(in *input) (string, error) {
	files := []string{"app.py", "wsgi.py", "main.py", "application.py", "app/__init__.py", "src/app.py"}
	if mod, err := moduleWith(in, pyFlaskRE, files...); err == nil {
		return strings.ReplaceAll(mod, ".__init__", ""), nil
	}
	for _, f := range files {
		if in.exists(f) {
			if m := pyFlaskFactRE.FindStringSubmatch(in.read(f)); m != nil {
				mod := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSuffix(f, ".py"), "/", "."), ".__init__", "")
				return fmt.Sprintf("'%s:%s()'", mod, m[1]), nil
			}
		}
	}
	return "", errors.New("no Flask() application or create_app() factory found in app.py, wsgi.py, main.py, application.py or app/__init__.py, and no Procfile names one: add a Procfile `web: gunicorn <module>:app --bind 0.0.0.0:$PORT`")
}

// pythonStart fills the start command, and returns the servers it needs that
// the project does not declare (quoted pip arguments).
func pythonStart(in *input, d *pythonData, id string, deps map[string]bool) ([]string, error) {
	var pipArgs []string
	// A server the start command needs and the project does not declare.
	need := func(pkg string, extras string) {
		if !deps[pkg] {
			pipArgs = append(pipArgs, `"`+pkg+extras+`"`)
			in.assume("%s is not in the project's dependencies: the image installs the latest release of it (declare it to pin a version)", pkg)
		}
	}

	start := in.unit.Runtime.Start
	fromProcfile := in.unit.Runtime.StartSource == "procfile_web"
	switch id {
	case "django":
		if !fromProcfile {
			mod, err := djangoWSGIModule(in)
			if err != nil {
				return nil, err
			}
			start = fmt.Sprintf("gunicorn %s --bind 0.0.0.0:$PORT", mod)
			in.assume("start command is `%s` (the WSGI module read from settings.py), not detected from a Procfile", start)
		}
		need("gunicorn", "")
		d.Start = shellCmd(start)
	case "fastapi":
		if !fromProcfile {
			mod, err := moduleWith(in, pyFastAPIRE, "main.py", "app.py", "app/main.py", "src/main.py", "api/main.py")
			if err != nil {
				return nil, errors.New("no FastAPI() application found in main.py, app.py, app/main.py, src/main.py or api/main.py, and no Procfile names one: add a Procfile `web: uvicorn <module>:app --host 0.0.0.0 --port $PORT`")
			}
			start = fmt.Sprintf("uvicorn %s --host 0.0.0.0 --port $PORT", mod)
			in.assume("start command is `%s` (the app found on disk), not detected from a Procfile", start)
		}
		need("uvicorn", "[standard]")
		d.Start = shellCmd(start)
	case "flask":
		if !fromProcfile {
			target, err := flaskTarget(in)
			if err != nil {
				return nil, err
			}
			start = fmt.Sprintf("gunicorn %s --bind 0.0.0.0:$PORT", target)
			in.assume("start command is `%s` (the app found on disk), not detected from a Procfile", start)
		}
		need("gunicorn", "")
		d.Start = shellCmd(start)
	default:
		if start == "" {
			return nil, errors.New("no Procfile `web:` line: there is nothing for the image to run")
		}
		d.Start = shellCmd(start)
	}
	if fromProcfile {
		if pkg, extras := procfileServer(start); pkg != "" && !deps[pkg] {
			need(pkg, extras)
		}
	}
	return pipArgs, nil
}

var procfileServerRE = regexp.MustCompile(`^(gunicorn|uvicorn|hypercorn|daphne|waitress-serve)\b`)

// procfileServer is the pip package (and extras) that provides the server a
// Procfile web command starts, "" when it starts something else.
func procfileServer(start string) (pkg, extras string) {
	m := procfileServerRE.FindStringSubmatch(start)
	switch {
	case m == nil:
		return "", ""
	case m[1] == "waitress-serve":
		return "waitress", ""
	case m[1] == "uvicorn":
		return "uvicorn", "[standard]"
	}
	return m[1], ""
}
