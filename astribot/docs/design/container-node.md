# rlark-container-node: a node without a kubelet

[中文](container-node.zh.md)

## What it is

`container-node` (`apps/rlark/astribot/cmd/container-node`, package `apps/rlark/astribot/containernode`) is one Go program that makes a machine a node of an RLark member cluster when that machine cannot run a kubelet. It:

- runs the site tunnel (`station-gateway`) the way the `rlark-station-gateway.service` unit does on an admitted machine;
- redeems an RLark admission code and bootstraps a kubelet client credential, as `station-bootstrap` and `kubeadm join` do;
- registers the Kubernetes Node, reports its status and renews its Lease;
- runs the Pods bound to the node as processes under `proot`, each container in a root of its own;
- serves the kubelet API that `kubectl logs`, `kubectl exec` and metrics use.

## Why

GPU capacity on the Kingsoft 星流 platform comes as containers, not machines. Such a container runs as root with `NET_ADMIN` and `IPC_LOCK`, can use `/dev/net/tun`, WireGuard and `ptrace`, but has no `SYS_ADMIN`, cannot mount anything, sees cgroup v2 read-only and has no PID or mount namespaces of its own. containerd and the kubelet need all of those, so the container cannot be an ordinary node. Fleet and RLark still schedule work on it through the cluster, as on any other node: the same Jobs, Pods, DaemonSets, logs and exec. `container-node` fills the kubelet's place with what such a container allows.

## How a node joins

The node joins like an admitted machine that reaches Station API only through its tunnel (`astribot/station/bootstrap/tunnel.sh`).

1. **Prepare the state directory** on shared storage (it survives a replacement of the machine) with mode 0700: it holds the node's WireGuard and kubelet private keys. On Kingsoft put it on KPFS, not KS3, whose mount shows every file 775. KPFS enforces the mode for non-root users only; every 星流 task runs as root, so any task that mounts the same KPFS can still read it. If the keys were ever readable elsewhere, make new ones (see [Replacing the keys](#replacing-the-keys)). Put the `station-gateway` program from the station-bootstrap bundle at `<state>/bin/station-gateway`. Afterwards the `station-agent-host` DaemonSet's gateway keeper keeps it current there. Build our proot with `astribot/container-node/proot/build.sh <state>/bin/proot` on the machine and name it in `proot` (see [proot](#proot); it links `libtalloc2`), and install `iptables` (the gateway keeps its rules with `iptables`; without it the tunnel comes up but its names and readiness are not written).
2. **Write the config file** (reference below), next to the state directory.
3. **Make the key** and print its public half:

   ```bash
   container-node public-key --config <file>
   ```

4. **Declare the node** in the SiteNetwork (`rlarkctl network spec -o json`, edit, `rlarkctl network set-spec -f spec.json`): an entry in `spec.nodes` with `clusterID`, `nodeName`, `publicKey` and a pinned tunnel `address` (role Leaf). The container has no public address, so it dials a hub. At least one Kingsoft Cloud hub with a public endpoint must have `relay: true` (`rlarkctl network relay <cluster> <hub> on`). Set the site's `relay` to it when the site has other relays.
5. **Put the declared document**: copy the node's `config` from SiteNetwork `status.declared[]` to `<state>/station/bootstrap.json`. The machine's `/etc/rlark/station` is linked to `<state>/station`.
6. **Issue an admission code**: `rlarkctl admission issue --cluster-id <cluster> --node-name <node> --category Server --out code.json`. Put `code` into `admissionCode`. Put the CA digest that `command` checks with `sha256sum` into `stationAPICAHash`.
7. **Run one command** and keep it running (the platform's start command, or a supervisor):

   ```bash
   container-node --config <file>
   ```

   A machine that restarts and takes no start command (a dev task) keeps `astribot/container-node/start.sh` beside its nodes' state directories on shared storage, with `libtalloc2`, `iptables` and what they need in `debs/`. After each start, `bash <that directory>/start.sh <node>` installs the packages, makes the keepalive's Python and starts the program, without the network or an image of its own; it does nothing where the program runs already.

On start the program:

1. links `/var/lib/station/wg`, `/etc/rlark/station`, `/opt/rlark/bin` and the gateway unit's drop-in directory to the state directory;
2. kills processes an earlier run left behind;
3. starts the tunnel and waits for an address on `tunnelInterface`;
4. redeems the code through the tunnel and keeps the answer in `<state>/join.json`. Until the node holds its client certificate, each start redeems again: the join token lasts 30 minutes, and Station API gives the same key a fresh one. After that the code is not needed again. Station API answers 202, 503 and 429 are waited out; other answers are refusals;
5. reads `kube-public/cluster-info` (one cluster) and trusts only the CA certificate whose public-key hash matches the answer's, for the API server and for client certificates of the kubelet API;
6. requests a client certificate through a CSR (signer `kubernetes.io/kube-apiserver-client-kubelet`, `system:node:<node>`) and rotates it with client-go's certificate manager;
7. then serves the node.

The node carries `station.rlark.io/network=host`, the label of joined machines. The `station-agent-host` DaemonSet therefore lands on it and enrolls it with Station API as it does every node. It also carries `rlark.io/container-node=true`: DaemonSets that work on the machine's host through `nsenter -t 1` (`node-ssh-keys`) keep off it, since a container has no host of its own.

### Replacing the keys

Stop the node, then delete `<state>/wg/private.key`, `<state>/join.json` and `<state>/pki/`. Run step 3 again and put the new public key in the node's SiteNetwork entry, then steps 5 and 6 (the old code is spent), and start it. The node requests a new client certificate. A Kubernetes client certificate cannot be revoked: the old one stays valid until it expires, limited by the Node authorizer to this node's objects.

The same works for a node that has enrolled already: the key in its SiteNetwork entry wins over the one it enrolled with, so its hubs take the new key as soon as the SiteNetwork is set, and the node is off the tunnel from then until it starts with that key.

## What is identical to a bare-metal node

- **The Node object:**
  - labels and taints from the admission, set only when the Node is created, as a kubelet's `--node-labels`. Later changes by others stay, for example removing `rlark.io/enabled` to unmanage the node. Status is applied server-side with field manager `rlark-container-node`;
  - addresses: InternalIP is the tunnel address;
  - capacity: `cpu`, `memory`, `ephemeral-storage`, `pods`, `nvidia.com/gpu`, `rdma/hca`;
  - conditions, `nodeInfo`, the kubelet port;
  - a Lease renewed every 10 s, before the status and independent of it; each round's API calls end after 10 s.
- **Pods:**
  - **Containers:** init containers, then containers; image `ENTRYPOINT`/`CMD`/`Env`/`WorkingDir`/`User` (a name is looked up in the image's `/etc/passwd` and `/etc/group`); `$(VAR)` expansion; env from values, fields, Secrets and ConfigMaps; `envFrom`.
  - **Volumes:** emptyDir (Memory in `memoryDirectory`); secret, configMap, downwardAPI and projected (including bound service account tokens, renewed at 80 % of their life), written atomically and refreshed every 60 s; hostPath (an untyped one whose source is missing becomes a directory, as with containerd); PVC and ephemeral volumes through `storageClasses`; subPath.
  - **Lifecycle:** restart policies with CrashLoopBackOff (10 s doubling to 5 min, reset after 10 min of running); startup, liveness and readiness probes (exec, httpGet, tcpSocket; an exec probe or preStop is over when its command is, and what the command left behind ends with it; a timed-out one is killed with its whole process group); preStop; grace periods; the standard container reasons, pod conditions and phase; events.
  - **Deletion:** the pod is stopped and cleaned up, its final status is written (Succeeded if every container exited 0, otherwise Failed, with Terminated container states), and it is deleted with grace 0 and a UID precondition, as the kubelet does. A Job with a podFailurePolicy releases its pod only once the phase is final.
- **Mount points:** each bind's mount point is made in the container's root before it starts, following the image's symlinks inside the root, as runc does. The root is also bound at its own host path inside the container: proot does not translate `/proc/self/maps`, whose library paths programs open again (vLLM finds `libcudart` so).
- **Images:** pulled from the registry with `imagePullSecrets` and the registry CAs, linux/amd64 from an index, verified by digest, cached per digest under `<work>/images`. Pods that need the same image share one download, which goes on when the pod that started it is deleted.
- **Logs:** CRI format under `<work>/pods/<uid>/logs/<container>/<restart>.log`. `kubectl logs` supports `--previous`, `--tail`, `--since`, `--timestamps`, `--limit-bytes` and `-f`. `>> /proc/1/fd/1` inside a container reaches its log. A log is rotated at 50 MiB with one older file kept (`<restart>.log.1`), and only the current run's and the previous run's logs are kept; `kubectl logs` reads the current file, as with a kubelet.
- **GPUs:** each container sees only the GPUs it was given, numbered from 0, and the driver's libraries and tools, as with the NVIDIA container runtime; like its update-ldcache hook, `ldconfig` runs in the container's root before it starts, so the libraries are in its linker cache.
- **The kubelet API:** `/healthz`, `/containerLogs`, `/exec` (SPDY, `v4.channel.k8s.io`, with tty) and `/stats/summary`. Callers must present a client certificate from the cluster CA and be the API server (`kube-apiserver-kubelet-client`) or an administrator group.

## What is not

- **No PID isolation.** All containers share the machine's PID space and see each other's processes. Place one Run's pods per node. A container's processes are found by the environment variable `RLARK_CONTAINER_NODE_ID`, by the root on their proot's command line and their `TracerPid` (a container of another user's environment is unreadable without CAP_SYS_PTRACE), and by their process group. A process that clears its environment and also leaves its process group cannot be stopped by the agent.
- **No resource limits.** There are no cgroups. CPU and memory requests and limits are scheduling hints only. Allocatable equals capacity, and MemoryPressure and PIDPressure are always False.
- **No pod network.** Every pod uses the host network. Its pod IP is the node's tunnel address, and ports of different pods on one node must not clash.
- **No RDMA unless the host has it.** `rdma/hca` is advertised as configured. When `rdma.available` is false, a container that asks for `rdma/hca` gets `NCCL_NET=Socket` on `rdma.socketInterface`, and its `NCCL_IB_*` variables are removed.
- **readOnly mounts are not enforced.** Neither `readOnlyRootFilesystem` nor fsGroup ownership is applied.
- **DaemonSets it provides itself.** Pods of the DaemonSets listed in `provided` (CNI, kube-proxy, device plugins, CSI node plugins) are reported Running and Ready and never started; deleting one reports its containers Completed. The node does their work itself, or the work is not needed. Other DaemonSet pods (`rlark-agent-node`, `station-agent-host`, `registry-trust`) run for real.
- **Each run of a container starts from a fresh copy of its image root.** Files written in one run are gone in the next.
- **Not supported:**
  - postStart hooks, `subPathExpr`;
  - gRPC probes (they always pass);
  - readiness gates, qosClass;
  - per-pod stats in `/stats/summary`;
  - WebSocket exec, attach and port-forward.
- **An exec session waits for what its command left behind.** proot goes on until every process it traces has ended, so `kubectl exec <pod> -- sh -c "server & exit 3"` returns only when `server` ends, with the status of the last process.
- **The image cache makes room as the kubelet's does.** When the disk is 85% full, images no container of the node is of go, the longest unused first, until it is 80% full; it is looked at every five minutes.
- **The agent is not a child subreaper.** Processes orphaned inside containers are reaped by the machine's PID 1. If `container-node` itself is PID 1, run it under an init such as `tini`.

## Config reference

One YAML file, read strictly (unknown fields are an error).

| Field | Default | Meaning |
|---|---|---|
| `nodeName` | required | The Node's name, as declared and admitted. |
| `clusterID` | required | The member cluster. |
| `stateDirectory` | required | Shared storage, kept across machine replacements: WireGuard key, `station/` documents, `bin/station-gateway`, gateway drop-ins (`unit.d/`), `join.json`, `pki/` (kubelet client and serving certificates), `system-uuid`, `gpus.json`. |
| `workDirectory` | `/var/lib/rlark-container-node` | Local disk: image cache, container roots, logs, emptyDirs. |
| `memoryDirectory` | `/dev/shm/rcn` | emptyDir volumes of medium Memory, each at `<memoryDirectory>/<first 8 characters of the pod UID>/<volume>`. Keep it short: proot moves a Unix socket whose translated path is longer than 108 bytes to one file per proot, where a second one replaces the first (Ray binds its raylet and object store sockets under `/dev/shm`). |
| `stationAPI` | required | Station API through the tunnel, e.g. `https://10.254.240.1:18443`. |
| `admissionCode` | | The admission code. Keep it until the node has its client certificate (`<state>/pki/kubelet-client-current.pem`); after that it can be removed. |
| `stationAPICAHash` | | sha256 of Station API's CA certificate, as hex or `sha256:<hex>`. |
| `kubeletPort` | `10250` | Port of the kubelet API. |
| `kubeletVersion` | required | Reported in `nodeInfo`; use the cluster's version. |
| `proot` | `proot` | The proot program; containers run its copy in `workDirectory`. |
| `tunnelInterface` | `st-wg0` | Its IPv4 address is the node's InternalIP. |
| `rdma.hca` | `0` | `rdma/hca` capacity. |
| `rdma.available` | `false` | Whether containers can open the HCAs. |
| `rdma.socketInterface` | | NCCL/Gloo socket interface when RDMA is not available. |
| `storageClasses` | | StorageClass name to local directory: a PV of that class is that directory. |
| `labels` | | Extra node labels the node vouches for, e.g. `storage.rlark.io/<id>=true`. |
| `provided` | | DaemonSets (`namespace/name`) whose pods are reported running and not started. |
| `registryCAs` | | Registry `host:port` to the CA file of its certificate; these registries are reached directly, never through the proxy of the environment. |
| `keepalive` | | Command run on every GPU no container holds, with `{gpu}` replaced by the N of `/dev/nvidiaN`. It is stopped before the GPU is given to a container. The platform reclaims GPUs that stay idle. |
| `keepaliveHeld` | | The same on every GPU a container holds: a server without requests looks idle too. The command must yield to the container. For both, `astribot/container-node/gpu_keepalive.py` in `<state>/bin/`, with `--held` for this one; its header says when it computes and how much memory it takes. |

## proot

One proot traces every process and thread of a container, so its single tracer serves the whole container. Upstream
proot v5.5.0 is not enough for Fleet's Ray nodes, which run thousands of threads:

- Every stop is collected with `waitpid(-1, __WALL)`, which makes the kernel walk the tracer's whole list of traced
  threads, newest first. At about 9,000 threads a stop cost about 330 us, and long-lived threads (raylet, a driver's
  main thread) waited longest. With Ray's default prestart (a worker per CPU) the raylet stopped answering its agent
  and the node never came up.
- Ubuntu 22.04's proot 5.1.0 also does not translate `statx`, so `ls`, `stat` and `cp` miss paths only the container
  root has.

`astribot/container-node/proot/proot.patch` (on v5.5.0) changes how proot waits and what it traces, not how it
translates paths:

- stops are learned from `SIGCHLD` through a signalfd and collected with `waitpid(tid)` (O(1) on 5.15); merged
  signals are recovered by a paced sweep; a new thread's or child's stop is taken at once with its creator's;
- tracees are found through a pid hash, terminated ones freed from their own list, and each tracee keeps its children,
  so no step walks every tracee;
- `PTRACE_O_TRACEEXIT` only for tracees an emulated ptracer asks it for; `prctl` traps only the options proot handles,
  `prlimit64`/`setrlimit` only `RLIMIT_STACK`; `wait4` has no exit stop when no emulated ptracer waits;
- an `execve` from a thread other than the leader hands the leader's pid, parent and children to that thread (stock
  proot crashed the program).

Measured with a Ray node of 160 CPUs over the Fleet runtime image: all 162 prestarted workers register in about
30 s (native 6 s; stock proot: never), a `stat` from an old thread among 4,000 takes 22 us (stock 229 us, native
1.5 us), and the tracer uses about 16% of a core in steady state. The remaining difference: a container's processes
still share one tracer, so a burst of stops elsewhere in the container delays a thread's clone or syscall by tens of
milliseconds. Fleet's rollout loop on this node still stalls past 0.2 s about once a minute, a few times per robot
past 1 s in a 20-round run (bare metal: about once in 1.5 hours). In the one such run whose stall dumps were analysed
(53 stalls), the loop thread was inside a `print` to stdout at every stall, waiting for the GIL or its pipe; the cause
is not pinned down yet (a thread-per-request plus `stat` storm on the node stalls the loop 40 ms at most), and the
tracer reports below are there to settle it. Several tracer threads or seccomp user notification would remove it.

To tell a busy tracer from a blocked one, the tracer reports every stop it takes more than 20 ms to handle
(`stop of pid … took … ms`, a warning) and once a minute its load (`tracer: N stops in 60 s, busy …%, busiest second
…%, longest stop … ms`) on the container's stderr. A "second" there runs to the first stop at least 1 s after it
starts, and its load is the share of that time spent in stops, so it never exceeds 100%.

The proot binary is not delivered declaratively: each container node builds it with `build.sh` into its state
directory, and a new patch reaches a node only when someone rebuilds there. At start the agent copies it to
`<workDirectory>/proot` (mode 0755) and runs containers with that copy, since a container that runs as another user
(`station-agent` runs as 65532) cannot reach the 0700 state directory; a rebuilt proot takes effect when the agent restarts.

Known gaps of the patch, found by review, neither hit by Fleet's workloads:

- A child whose forking parent is killed before its fork event, under a live subreaper (an init such as `tini -s`,
  or `PR_SET_CHILD_SUBREAPER`), stays stopped until the subreaper exits, and the tracer sweeps every 1 ms meanwhile.
  Upstream proot leaves such children stopped too.
- `PTRACE_TRACEME` from a child forked by a non-leader thread that was then replaced by an `execve` crashes proot, as in
  upstream proot.

## Failure and recovery

- **The agent restarts.** Processes of the previous run are killed at start: containers, GPU keepers and the gateway. They carry the marker variable. Each pod is rebuilt from its status. A container that was running ends as Terminated with code 137 ("stopped when the node agent restarted"), and its restart policy decides as for any exit: under Always or OnFailure it starts again with `restartCount + 1` after the back-off; under Never it stays terminated and the pod fails. Containers that had already terminated, including completed init containers, stay terminated. GPU assignments come back from `gpus.json`, so a container gets the same GPUs. Pods deleted while the agent was down are cleaned up: their directories, volumes and GPUs.
- **The machine is replaced.** Start the same command with the same config on the new machine. Everything that identifies the node lives in the state directory:
  - the WireGuard key, so the SiteNetwork declaration stays valid;
  - the admission answer, so no new code is needed;
  - the kubelet certificates;
  - the system UUID. Station's record of the node keys on it, and a new UUID would conflict.

  Images, container roots and logs are local and rebuilt. The emptyDirs are empty, so a pod still bound to the node runs its init containers again, unless its restart policy (Never) already ends it. GPU assignments of pods that no longer exist are released at start.
- **The tunnel drops.** `station-gateway` is restarted 2 s after any exit, and the `ExecStartPre=` lines of its drop-ins run before each start, as systemd would. The gateway keeper may replace the program and stop it to upgrade.
- **The API server is unreachable.** Status and Lease rounds are retried every 10 s. Running containers keep running, and the Node becomes NotReady in the cluster's view after the Lease expires.
- **A registry goes silent.** A pull that receives nothing for 3 minutes fails, and the container's back-off tries again.
- **A start step fails** (pull, mount, config). The container shows the kubelet's reason (`ErrImagePull`, `ImagePullBackOff`, `CreateContainerConfigError`, `CreateContainerError`, `RunContainerError`). Mounts are retried every 10 s with a `FailedMount` event.
- **The admission is refused**, or names another node or cluster. The command exits with the reason and keeps nothing. Issue a new code.
