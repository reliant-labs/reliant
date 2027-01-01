package mlremediate

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// CommandsFor are the commands a person runs to carry out a on cluster (a kube
// context), each with an explicit --context: the ones [Plan] puts in
// [Action.Commands], built again from the action's other fields. A host that
// received the action from elsewhere shows these, never the Commands it was
// sent.
//
// It is empty, never nil, for an action it does not know, and for one whose
// fields are missing or not what a Kubernetes object can hold (a name, a
// namespace, a UID): such an action has nothing a person should run.
// a.Commands is not read.
func CommandsFor(cluster string, a Action) []string {
	if commands := commandsFor(cluster, a); commands != nil {
		return commands
	}
	return []string{}
}

func commandsFor(cluster string, a Action) []string {
	if cluster == "" || !printable(cluster) || !labelValue(a.ID) {
		return nil
	}
	k := "kubectl --context " + shellQuote(cluster)
	if a.Do == DoCordonNode {
		if !objectName(a.Subject.Name) {
			return nil
		}
		return []string{
			k + " cordon " + a.Subject.Name,
			k + " annotate node " + a.Subject.Name + " " + AnnotationRemediation + "=" + a.ID + " --overwrite",
		}
	}
	if a.Run == nil || !objectName(a.Run.Namespace) || !labelValue(a.Run.UID) {
		return nil
	}
	n := k + " -n " + a.Run.Namespace
	switch a.Do {
	case DoReplace, DoRestartWorkers:
		if len(a.Pods) == 0 {
			return nil
		}
		for _, pod := range a.Pods {
			if !objectName(pod) {
				return nil
			}
		}
		return []string{n + " delete pod " + strings.Join(a.Pods, " ") + " --grace-period=30 --wait=false"}
	case DoResume:
		return []string{n + " get pods -l " + runSelector(*a.Run) + " -L " + LabelRestartAttempt}
	case DoDump:
		// Record-only: a person collects the dump the ranks wrote (or
		// triggers it through TORCH_NCCL_DEBUG_INFO_PIPE_FILE inside the pod).
		return []string{n + " get events --field-selector reason=ForgeRemediation"}
	case DoRewind:
		return rewindCommands(k, n, a)
	}
	return nil
}

// rewindCommands are what a person runs for a rewind: the ConfigMap the
// run's workers read, then the restart. The ledger's record and fence is the
// executor's (RewindMlRun); by hand, run them only after it.
func rewindCommands(k, n string, a Action) []string {
	env := RewindEnv(a)
	if !objectName(a.Run.Name) || env[EnvResumeFrom] == "" || !printable(env[EnvResumeFrom]) {
		return nil
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	create := n + " create configmap " + RewindConfigMapName(a.Run.Name)
	for _, key := range keys {
		create += " --from-literal=" + shellQuote(key+"="+env[key])
	}
	create += " --dry-run=client -o yaml | " + k + " apply -f -"
	return []string{
		create,
		n + " delete pod -l " + runSelector(*a.Run) + "," + LabelRestartAttempt + "=" + strconv.Itoa(a.Run.Attempt) +
			" --grace-period=" + strconv.FormatInt(RewindGraceSeconds, 10) + " --wait=false",
	}
}

func runSelector(r Run) string {
	if r.Kind == "Job" {
		return "batch.kubernetes.io/controller-uid=" + r.UID
	}
	return LabelJobSetUID + "=" + r.UID
}

var (
	objectNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	labelValueRE = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?$`)
)

// objectName reports whether s can name a Kubernetes object. Such a name holds
// nothing a shell reads and never starts a flag.
func objectName(s string) bool { return len(s) <= 253 && objectNameRE.MatchString(s) }

// labelValue is objectName for a label's or annotation's value: a UID, an id.
func labelValue(s string) bool { return len(s) <= 63 && labelValueRE.MatchString(s) }

// printable reports whether s holds no control or other invisible character,
// which a terminal could act on inside quotes too.
func printable(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// shellQuote quotes s for a POSIX shell when it holds anything but the
// characters of a Kubernetes name or context.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:/@=", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
