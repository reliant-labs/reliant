package stackdetect

import (
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// pythonDeps are the lowercase names of the dependencies a Python project
// declares: requirements.txt (and the common requirements/*.txt names),
// pyproject.toml (PEP 621 and Poetry), Pipfile.
func pythonDeps(s *scan) map[string]bool {
	deps := map[string]bool{}
	for _, name := range []string{"requirements.txt", "requirements/base.txt", "requirements/production.txt", "requirements/prod.txt"} {
		for _, line := range strings.Split(s.read(name), "\n") {
			if n := requirementName(line); n != "" {
				deps[n] = true
			}
		}
	}
	if raw := s.read("pyproject.toml"); raw != "" {
		var doc struct {
			Project struct {
				Dependencies []string            `toml:"dependencies"`
				Optional     map[string][]string `toml:"optional-dependencies"`
			} `toml:"project"`
			Tool struct {
				Poetry struct {
					Dependencies map[string]any `toml:"dependencies"`
				} `toml:"poetry"`
			} `toml:"tool"`
		}
		if _, err := toml.Decode(raw, &doc); err == nil {
			for _, d := range doc.Project.Dependencies {
				if n := requirementName(d); n != "" {
					deps[n] = true
				}
			}
			for _, group := range doc.Project.Optional {
				for _, d := range group {
					if n := requirementName(d); n != "" {
						deps[n] = true
					}
				}
			}
			for d := range doc.Tool.Poetry.Dependencies {
				deps[normalizePyName(d)] = true
			}
		}
	}
	if raw := s.read("Pipfile"); raw != "" {
		var doc struct {
			Packages map[string]any `toml:"packages"`
		}
		if _, err := toml.Decode(raw, &doc); err == nil {
			for d := range doc.Packages {
				deps[normalizePyName(d)] = true
			}
		}
	}
	return deps
}

var requirementNameRE = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)`)

// requirementName is the lowercase project name of a requirement line
// ("Django[argon2]>=5" is "django"); "" for a comment, an option or a blank.
func requirementName(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
		return ""
	}
	m := requirementNameRE.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return normalizePyName(m[1])
}

func normalizePyName(n string) string {
	return strings.ToLower(strings.NewReplacer("_", "-", ".", "-").Replace(n))
}

func pythonStack(id, framework string) Stack {
	return Stack{ID: id, Language: "python", Framework: framework}
}

func pythonMarker(s *scan) string {
	return s.first("pyproject.toml", "requirements.txt", "Pipfile", "setup.py")
}

func detectDjango(s *scan) (Unit, bool, string) {
	if !s.file("manage.py") {
		return Unit{}, false, ""
	}
	if !strings.Contains(s.read("manage.py"), "django") {
		return Unit{}, false, ""
	}
	return djangoUnit(s, "manage.py"), true, ""
}

func djangoUnit(s *scan, marker string) Unit {
	u := s.unit(marker, "a Django app", pythonStack("django", "Django"))
	u.Build = Build{Kind: BuildNone}
	u.External = externalPython
	templateBuild(&u, s, "django")
	setProcfile(&u, s, "python manage.py runserver 0.0.0.0:8000", 8000)
	return u
}

func detectPython(s *scan) (Unit, bool, string) {
	marker := pythonMarker(s)
	if marker == "" {
		return Unit{}, false, ""
	}
	deps := pythonDeps(s)
	var u Unit
	switch {
	case deps["django"]:
		u = djangoUnit(s, marker)
		return u, true, ""
	case deps["fastapi"]:
		u = s.unit(marker, "a FastAPI app", pythonStack("fastapi", "FastAPI"))
		guess := ""
		for _, entry := range []string{"main", "app"} {
			if s.file(entry + ".py") {
				guess = "uvicorn " + entry + ":app --host 0.0.0.0 --port 8000"
				break
			}
		}
		u.Build = Build{Kind: BuildNone}
		templateBuild(&u, s, "fastapi")
		setProcfile(&u, s, guess, 8000)
		if u.Runtime.Start == "" {
			u.Build = Build{Kind: BuildNone}
			u.Runtime = Runtime{Kind: RuntimeService, Port: 8000, PortSource: PortGuess,
				Note: "no main.py or app.py holds the app, and no Procfile names it: add a Procfile `web: uvicorn <module>:app --host 0.0.0.0 --port $PORT` and forge builds it from its FastAPI Dockerfile, or add a Dockerfile"}
		}
	case deps["flask"]:
		u = s.unit(marker, "a Flask app", pythonStack("flask", "Flask"))
		u.Build = Build{Kind: BuildNone}
		templateBuild(&u, s, "flask")
		setProcfile(&u, s, "flask run --host 0.0.0.0 --port 5000", 5000)
	default:
		u = s.unit(marker, "a Python app", pythonStack("python", "Python"))
		u.Build = Build{Kind: BuildNone}
		u.Runtime = Runtime{Kind: RuntimeService, Note: "no web framework recognized; forge builds and hosts a service from a Dockerfile: add one"}
		setProcfile(&u, s, "", 0)
		if u.Runtime.StartSource == StartProcfile {
			// A Procfile names the web process: forge's Python Dockerfile
			// runs exactly that.
			templateBuild(&u, s, "python")
		}
	}
	u.External = externalPython
	return u, true, ""
}

// setProcfile fills a unit's start command and port: a Procfile's `web:` line
// (detected), else fallback (a guess; "" for none). The port is one the start
// command binds, else guessPort (a guess; 0 for none).
func setProcfile(u *Unit, s *scan, fallback string, guessPort int) {
	if cmd := procfileWeb(s); cmd != "" {
		u.Runtime.Start, u.Runtime.StartSource = cmd, StartProcfile
	} else if fallback != "" {
		u.Runtime.Start, u.Runtime.StartSource = fallback, StartGuess
	}
	if p := portInCommand(u.Runtime.Start); p > 0 && u.Runtime.StartSource == StartProcfile {
		u.Runtime.Port, u.Runtime.PortSource = p, StartProcfile
		return
	}
	if guessPort > 0 {
		u.Runtime.Port, u.Runtime.PortSource = guessPort, PortGuess
	}
}

var procfileWebRE = regexp.MustCompile(`(?m)^web:\s*(.+?)\s*$`)

func procfileWeb(s *scan) string {
	if m := procfileWebRE.FindStringSubmatch(s.read("Procfile")); m != nil {
		return m[1]
	}
	return ""
}
