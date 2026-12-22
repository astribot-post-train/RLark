# What the scripts here that run the installer image on a node share. Sourced:
# PULL_SECRET (name of an image pull secret) and JOB_NAMESPACE (where it is and
# the Jobs run; kube-system) come from the environment.
stamp() { echo "$(date +%T) $*"; }
NS=${JOB_NAMESPACE:-kube-system}
pull=; [[ -z ${PULL_SECRET:-} ]] || pull="imagePullSecrets: [{name: $PULL_SECRET}]"
fail() { echo "$*" >&2; exit 1; }
# wait_seconds SECONDS COMMAND...: COMMAND, quiet, every 2 s until it succeeds;
# false if it has not after SECONDS.
wait_seconds() {
  local deadline=$((SECONDS + $1)); shift
  until "$@" >/dev/null 2>&1; do
    (( SECONDS < deadline )) || return 1
    sleep 2
  done
}
# api_ready KUBECTL: the API of the cluster KUBECTL talks to is ready.
api_ready() { $1 get --raw /readyz >/dev/null 2>&1; }
# node_ready KUBECTL NODE: NODE reports itself Ready.
node_ready() { [[ $($1 get node "$2" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}') == True ]]; }
# job_name TEXT: TEXT as the name of a Job, at most 63 characters.
job_name() { echo "$1" | cut -c1-63 | sed 's/-*$//'; }
job_failed() { [[ $($1 -n "$NS" get job "$2" -o jsonpath='{.status.failed}') -ge 1 ]]; } # KUBECTL JOB
# job_log_end KUBECTL JOB: the last lines of the Job's log, for the person at the terminal.
job_log_end() { $1 -n "$NS" logs "job/$2" --tail=8 >&2 || true; }

# node_etcdctl KUBECTL NODE ARGS...: etcdctl in the etcd pod of the control-plane
# node NODE; KUBECTL is the caller's kubectl function for its cluster.
node_etcdctl() {
  local kubectl=$1 node=$2; shift 2
  $kubectl -n kube-system exec "etcd-$node" -- etcdctl --cacert /etc/kubernetes/pki/etcd/ca.crt \
    --cert /etc/kubernetes/pki/etcd/server.crt --key /etc/kubernetes/pki/etcd/server.key "$@"
}

# node_job KUBECTL NAME NODE APP CONTAINER [ARG...]: a Job that runs IMAGE on
# NODE, privileged and in the host's namespaces, as the container CONTAINER
# with the arguments ARG and the environment its standard input lists (YAML
# list items). KUBECTL is the caller's kubectl function for the node's cluster.
node_job() {
  local kubectl=$1 name=$2 node=$3 app=$4 container=$5 env
  shift 5
  env=$(sed 's/^/        /')
  $kubectl apply -f - >/dev/null <<JOB
apiVersion: batch/v1
kind: Job
metadata: {name: $name, namespace: $NS, labels: {app: $app}}
spec:
  backoffLimit: 0
  ttlSecondsAfterFinished: 86400
  template:
    metadata: {labels: {app: $app}}
    spec:
      nodeName: "$node"
      hostNetwork: true
      hostPID: true
      restartPolicy: Never
      tolerations: [{operator: Exists}]
      $pull
      containers:
      - name: $container
        image: $IMAGE
        imagePullPolicy: IfNotPresent
        securityContext: {privileged: true}
        args: [$(IFS=,; echo "$*")]
        env:
$env
JOB
}
