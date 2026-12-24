#!/usr/bin/env bash
set -euo pipefail

: "${R:?set R to the runtime directory from controlPlane.variables.R}"

management_kubeconfig=${KUBECONFIG:-$R/identity/rlark-release/kubeconfig}
iam_dir=$R/iam
tokens_file=$iam_dir/upstream-tokens.json
signing_key=$iam_dir/submission-private.pem
verification_key=$iam_dir/submission-public.pem

umask 077 # every file made here, the credentials among them, is its owner's alone
mkdir -p "$iam_dir"
chmod 700 "$iam_dir"
exec 8>"$iam_dir/.upstream-tokens.lock"
flock 8
work_dir=$(mktemp -d "$iam_dir/.provision.XXXXXX")
trap 'rm -rf "$work_dir"' EXIT

namespace=${RLARK_MANAGEMENT_NAMESPACE:-default}
# Each Gateway role IAM calls with has the service account astribot-iam-<role>, kept in the Secret
# rlark-service-account-astribot-iam-<role>, and its token in the upstream token file under the role's name.
roles=(admin operator user)
declare -A old_digest

management_kubectl() { kubectl --kubeconfig "$management_kubeconfig" "$@"; }

# Publish the signing key first. If interrupted, the public key can be derived
# on the next run without replacing the original signing key.
provision_submission_keys() {
	if [[ ! -e $signing_key ]]; then
		if [[ -e $verification_key ]]; then
			printf 'The public submission key exists without its signing key. Restore the matching private key before proceeding.\n' >&2
			exit 1
		fi
		openssl genpkey -algorithm Ed25519 -out "$work_dir/submission-private.pem"
		mv "$work_dir/submission-private.pem" "$signing_key"
	fi
	openssl pkey -in "$signing_key" -pubout -out "$work_dir/submission-public.pem"
	if [[ ! -e $verification_key ]]; then
		mv "$work_dir/submission-public.pem" "$verification_key"
	elif ! cmp -s "$work_dir/submission-public.pem" "$verification_key"; then
		printf 'IAM submission keys do not match. Restore the matching key pair before proceeding.\n' >&2
		exit 1
	fi
}

# Snapshot every old object before generating or applying any replacement; an
# absent Secret leaves an empty snapshot and an empty digest. A snapshot has no
# resourceVersion: the server refuses a rollback that names the replaced one.
snapshot_secrets() {
	local role
	for role in "${roles[@]}"; do
		management_kubectl -n "$namespace" get secret --ignore-not-found "rlark-service-account-astribot-iam-$role" -o json |
			jq 'del(.metadata.resourceVersion)' >"$work_dir/$role.old.json"
		old_digest[$role]=""
		if [[ -s $work_dir/$role.old.json ]]; then
			old_digest[$role]=$(jq -er '.data["token-sha256"]' "$work_dir/$role.old.json" | base64 --decode)
		fi
	done
}

check_tokens_file() {
	if [[ -L $tokens_file || $(stat -c '%a' "$tokens_file") != 600 ]] ||
		! jq -e '[.admin, .operator, .user] | all(type == "string" and length > 0)' "$tokens_file" >/dev/null; then
		printf 'Existing IAM upstream token file is invalid or has unsafe permissions; refusing to rotate.\n' >&2
		exit 1
	fi
}

# Whether every token in the file is the one its Secret holds the digest of.
tokens_match_secrets() {
	local role digest
	for role in "${roles[@]}"; do
		digest=$(jq -j --arg key "$role" '.[$key]' "$tokens_file" | sha256sum | cut -d ' ' -f1)
		[[ ${old_digest[$role]} == "$digest" ]] || return 1
	done
}

# Gateway service-account credentials are random bearer tokens. Only their
# SHA-256 digests are written to the management namespace.
generate_tokens() {
	local role name token digest
	for role in "${roles[@]}"; do
		name=astribot-iam-$role
		token="rlsa.$name.$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n')"
		digest=$(printf '%s' "$token" | sha256sum | cut -d ' ' -f1)
		printf '%s' "$token" >"$work_dir/token-$role"
		if [[ -s $work_dir/$role.old.json ]]; then
			jq --arg digest "$digest" '.data["token-sha256"] = ($digest | @base64)' "$work_dir/$role.old.json" >"$work_dir/$role.json"
			continue
		fi
		jq -n --arg name "$name" --arg role "$role" --arg digest "$digest" --arg namespace "$namespace" '{
			apiVersion: "v1",
			kind: "Secret",
			metadata: {
				name: ("rlark-service-account-" + $name),
				namespace: $namespace,
				labels: {"rlark.io/service-account": "true"}
			},
			type: "Opaque",
			data: ({
				name: $name,
				description: ("Astribot IAM " + $role),
				role: $role,
				"tenant-ids": "default",
				"token-sha256": $digest
			} | map_values(@base64))
		}' >"$work_dir/$role.json"
	done
}

# Put back the Secrets of the roles named, removing those that did not exist.
restore_secrets() {
	local role rollback_failed=false
	for role in "$@"; do
		if [[ -s $work_dir/$role.old.json ]]; then
			if ! management_kubectl apply -f "$work_dir/$role.old.json" >/dev/null; then
				printf 'Failed to restore prior Secret astribot-iam-%s.\n' "$role" >&2
				rollback_failed=true
			fi
		elif ! management_kubectl -n "$namespace" delete secret "rlark-service-account-astribot-iam-$role" --ignore-not-found >/dev/null; then
			printf 'Failed to remove newly created Secret astribot-iam-%s.\n' "$role" >&2
			rollback_failed=true
		fi
	done
	if [[ $rollback_failed == true ]]; then
		printf 'Secret rollback was incomplete; inspect the management namespace before retrying.\n' >&2
	fi
}

apply_secrets() {
	local role attempted=()
	for role in "${roles[@]}"; do
		attempted+=("$role")
		if ! management_kubectl apply -f "$work_dir/$role.json" >/dev/null; then
			printf 'Could not provision Gateway service account astribot-iam-%s in namespace %s; restoring prior Secret state.\n' "$role" "$namespace" >&2
			restore_secrets "${attempted[@]}"
			exit 1
		fi
	done
}

write_tokens_file() {
	jq -n --rawfile admin "$work_dir/token-admin" --rawfile operator "$work_dir/token-operator" --rawfile user "$work_dir/token-user" \
		'{admin:$admin,operator:$operator,user:$user}' >"$work_dir/upstream-tokens.json"
	mv -f "$work_dir/upstream-tokens.json" "$tokens_file"
}

provision_submission_keys
if [[ ${1:-} == --submission-keys-only ]]; then
	printf 'IAM submission keys are provisioned.\n'
	exit 0
fi

snapshot_secrets
if [[ -e $tokens_file || -L $tokens_file ]]; then
	check_tokens_file
	if [[ ${1:-} != --rotate-upstream-tokens ]] && tokens_match_secrets; then
		printf 'IAM upstream tokens are already provisioned. Use --rotate-upstream-tokens to rotate them.\n'
		exit 0
	fi
fi
generate_tokens
apply_secrets
write_tokens_file
printf 'Provisioned IAM upstream service accounts and wrote %s with mode 0600. Restart astribot-iam to load the new tokens.\n' "$tokens_file"
