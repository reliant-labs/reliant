set -eu
# Rolls the workloads that read a FOLLOWED Secret when its value changes. Run
# by the forge-secret-roller CronJob (secretroll.go). Input:
#   ROLL_NAMESPACE  the namespace whose Deployments, StatefulSets and
#                   DaemonSets it looks at
# For each workload whose pod template carries forge.dev/secret-follow (the
# Secrets it reads that follow their store's latest version), it compares those
# Secrets' versions with the ones it last saw, kept in two annotations on the
# workload:
#   forge.dev/secret-seen      one fingerprint over all of them
#   forge.dev/secret-versions  "SEEN;NAME=HASH;NAME=HASH;": a hash for each
#                              Secret, and the secret-seen it was written with
# and does one of these:
#   never seen             record them (metadata only: a first deploy never
#                          rolls twice)
#   the same fingerprint   nothing to do
#   a Secret it followed before and follows now has another version
#                          record them, and set forge.dev/secret-rolled on the
#                          pod template, which rolls the workload as `kubectl
#                          rollout restart` does
#   only the list changed  record them: the list is on the pod template, so the
#                          release that changed it started new pods
# An older forge wrote secret-seen alone. While it matches, secret-versions is
# added without a roll; when it does not, nothing says which Secret changed, so
# the workload rolls. An older forge's script reads secret-seen as before, and
# leaves a secret-versions that no longer names it: that one is not used.
# Exit codes: 0 every workload looked at, 1 one or more could not be (the next
# run tries again).

NS=${ROLL_NAMESPACE:?ROLL_NAMESPACE is required}
WORK=$(mktemp -d)
export HOME="$WORK" KUBECACHEDIR="$WORK/cache"
FOLLOW=forge.dev/secret-follow
SEEN=forge.dev/secret-seen
VERSIONS=forge.dev/secret-versions
ROLLED=forge.dev/secret-rolled
MANAGER=forge-secret-roller
TAB=$(printf '\t')
status=0

# version prints one Secret's version and its uid: the data hash ESO stamps on a
# Secret it writes, else its resourceVersion, else "absent".
version() {
	if kubectl -n "$NS" get secret "$1" -o json >"$WORK/secret.json" 2>"$WORK/err"; then
		jq -r '.metadata | (.annotations["reconcile.external-secrets.io/data-hash"] // ("rv:" + .resourceVersion)) + " " + (.uid // "")' "$WORK/secret.json"
	elif grep -q 'NotFound' "$WORK/err"; then
		printf 'absent \n'
	else
		cat "$WORK/err" >&2
		return 1
	fi
}

fingerprint() { printf '%s' "$1" | sha256sum | cut -c1-16; }

for kind in deployments statefulsets daemonsets; do
	kubectl -n "$NS" get "$kind" -o json >"$WORK/list.json"
	jq -r --arg f "$FOLLOW" --arg s "$SEEN" --arg v "$VERSIONS" --arg r "$ROLLED" '
		def or_dash: if (. // "") == "" then "-" else . end; # read drops an empty field
		.items[]
		| (.metadata.annotations // {}) as $own
		| (.spec.template.metadata.annotations // {}) as $pod
		| select(($pod[$f] // "") != "")
		| [.metadata.name, $pod[$f], ($own[$s] | or_dash), ($own[$v] | or_dash), ($pod[$r] | or_dash)]
		| @tsv' "$WORK/list.json" >"$WORK/follow.tsv"
	while IFS="$TAB" read -r name secrets seen versions rolled; do
		state=""
		now=""
		changed=""
		failed=""
		for s in $(printf '%s' "$secrets" | tr ',' ' '); do
			if v=$(version "$s"); then
				state="$state$s=${v%% *};"
				# With the uid, which the workload does not name, so that a guessed
				# value cannot be tried against the hash from the workload alone.
				entry="$s=$(fingerprint "$s=$v")"
				now="$now$entry;"
				case "$versions" in
				*";$entry;"*) ;;
				*";$s="*) changed="$changed${changed:+,}$s" ;;
				esac # neither: newly followed
			else
				failed=1
			fi
		done
		if [ -n "$failed" ]; then
			printf '%s/%s: could not read %s; trying again next run\n' "$kind" "$name" "$secrets" >&2
			status=1
			continue
		fi
		sum=$(fingerprint "$state")
		now="$sum;$now"
		case "$versions" in
		"$seen;"*) ;;
		*) changed=$secrets ;; # none, or not of this secret-seen: which one is not known
		esac
		roll=""
		if [ "$sum" = "$seen" ]; then
			if [ "$now" = "$versions" ]; then continue; fi
		elif [ "$seen" != "-" ] && [ -n "$changed" ]; then
			roll=$sum
			# After changes of the list, a change can lead back to the versions of
			# the last roll. Setting the same value again would roll nothing.
			[ "$sum" != "$rolled" ] || roll="$sum-again"
		fi
		patch=$(jq -cn --arg s "$SEEN" --arg sum "$sum" --arg v "$VERSIONS" --arg now "$now" --arg r "$ROLLED" --arg roll "$roll" \
			'{metadata: {annotations: {($s): $sum, ($v): $now}}}
			| if $roll == "" then . else .spec.template.metadata.annotations[$r] = $roll end')
		what="recorded the versions of $secrets"
		[ -z "$roll" ] || what="rolled: $changed changed"
		if kubectl -n "$NS" patch "$kind" "$name" --type=merge --field-manager="$MANAGER" -p "$patch" >/dev/null; then
			printf '%s/%s: %s\n' "$kind" "$name" "$what"
		else
			status=1
		fi
	done <"$WORK/follow.tsv"
done
exit "$status"
