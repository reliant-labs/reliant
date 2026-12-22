set -eu
# Rolls the workloads that read a FOLLOWED Secret when its value changes. Run
# by the forge-secret-roller CronJob (secretroll.go). Input:
#   ROLL_NAMESPACE  the namespace whose Deployments, StatefulSets and
#                   DaemonSets it looks at
# For each workload whose pod template carries forge.dev/secret-follow (the
# Secrets it reads that follow their store's latest version), it fingerprints
# those Secrets' versions and compares the result with the workload's
# forge.dev/secret-seen annotation:
#   absent   record it (metadata only: a first deploy never rolls twice)
#   equal    nothing to do
#   changed  record it, and set forge.dev/secret-rolled on the pod template,
#            which rolls the workload as `kubectl rollout restart` does
# Exit codes: 0 every workload looked at, 1 one or more could not be (the next
# run tries again).

NS=${ROLL_NAMESPACE:?ROLL_NAMESPACE is required}
WORK=$(mktemp -d)
export HOME="$WORK" KUBECACHEDIR="$WORK/cache"
FOLLOW=forge.dev/secret-follow
SEEN=forge.dev/secret-seen
ROLLED=forge.dev/secret-rolled
MANAGER=forge-secret-roller
TAB=$(printf '\t')
status=0

# version prints one Secret's version: the data hash ESO stamps on a Secret it
# writes, else its resourceVersion, else "absent".
version() {
	if kubectl -n "$NS" get secret "$1" -o json >"$WORK/secret.json" 2>"$WORK/err"; then
		jq -r '.metadata.annotations["reconcile.external-secrets.io/data-hash"] // ("rv:" + .metadata.resourceVersion)' "$WORK/secret.json"
	elif grep -q 'NotFound' "$WORK/err"; then
		printf 'absent\n'
	else
		cat "$WORK/err" >&2
		return 1
	fi
}

for kind in deployments statefulsets daemonsets; do
	kubectl -n "$NS" get "$kind" -o json >"$WORK/list.json"
	jq -r --arg f "$FOLLOW" --arg s "$SEEN" '.items[]
		| select((.spec.template.metadata.annotations[$f] // "") != "")
		| [.metadata.name, .spec.template.metadata.annotations[$f], (.metadata.annotations[$s] // "-")]
		| @tsv' "$WORK/list.json" >"$WORK/follow.tsv"
	while IFS="$TAB" read -r name secrets seen; do
		state=""
		failed=""
		for s in $(printf '%s' "$secrets" | tr ',' ' '); do
			if v=$(version "$s"); then
				state="$state$s=$v;"
			else
				failed=1
			fi
		done
		if [ -n "$failed" ]; then
			printf '%s/%s: could not read %s; trying again next run\n' "$kind" "$name" "$secrets" >&2
			status=1
			continue
		fi
		sum=$(printf '%s' "$state" | sha256sum | cut -c1-16)
		[ "$sum" = "$seen" ] && continue
		if [ "$seen" = "-" ]; then
			patch=$(jq -cn --arg s "$SEEN" --arg v "$sum" '{metadata: {annotations: {($s): $v}}}')
			what="recorded the versions of $secrets"
		else
			patch=$(jq -cn --arg s "$SEEN" --arg r "$ROLLED" --arg v "$sum" \
				'{metadata: {annotations: {($s): $v}}, spec: {template: {metadata: {annotations: {($r): $v}}}}}')
			what="rolled: $secrets changed"
		fi
		if kubectl -n "$NS" patch "$kind" "$name" --type=merge --field-manager="$MANAGER" -p "$patch" >/dev/null; then
			printf '%s/%s: %s\n' "$kind" "$name" "$what"
		else
			status=1
		fi
	done <"$WORK/follow.tsv"
done
exit "$status"
