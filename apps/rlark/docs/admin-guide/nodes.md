# Node and Resource Management

## Managing Node Scheduling

Administrators can control whether a node accepts new workload by toggling its scheduling status.

### Pause Scheduling (Stop Scheduling)

- PATCH the Node resource: set `spec.unschedulable: true`
- Existing running Workers on the node are NOT affected and are not automatically marked failed
- New jobs will not be scheduled to this node
- Pause Scheduling is scoped to RLark. The Agent only sets the `rlark.io/unschedulable=true` label on the local Kubernetes Node, and every RLark workload template excludes that label with a required node affinity. RLark never writes the Kubernetes Node's `spec.unschedulable`, so Pods from workloads it does not manage keep being scheduled to the node
- This does not change `AgentConnected` or `Ready`: a Node with scheduling paused can remain connected and ready
- The Node list reports the Node as **Unavailable** with a **Cordoned** scheduling reason while the lifecycle phase remains `Cordoned`, because a node with scheduling paused cannot accept new work; existing workloads keep running
- Use this before maintenance, upgrades, or when the node is misbehaving
- A node cordoned outside RLark is reported as `KubernetesCordoned=True` in the Node's status and flagged in the node list. RLark does not manage that field, but a cordoned node cannot accept any Pod, so the Node Controller reports `Schedulable=False` with reason `KubernetesCordoned` and the Job scheduler stops placing new Tasks there
- Migration: nodes paused from scheduling by an earlier RLark release that also set the Kubernetes Node's `spec.unschedulable` stay cordoned, because RLark no longer manages that field. Release them explicitly with `kubectl uncordon <node>` once you confirm the node is healthy

## Draining a Node

Drain is a one-shot node maintenance operation. Use it when a node needs hardware repair, a reboot, an upgrade, or decommissioning and Tasks are still running on it, so those Tasks stop in an orderly way. Drain also blocks new placement. If you only need to block new placement while existing workloads keep running, use **Pause Scheduling** in the previous section.

### When to use it

- The node needs hardware repair, an OS upgrade, a reboot, or removal, and continuing to run workloads is unacceptable
- You need to stop RLark workloads on the node before maintenance instead of deleting the node or stopping Tasks one by one
- Do not use Drain for temporary scheduling control: use Pause Scheduling when you only need to block new placement, because Drain also stops existing Tasks on the node

### Difference from Pause Scheduling

| Operation | Blocks new placement | Stops existing Tasks on the node | Desired state written | Recovery |
|-----------|----------------------|----------------------------------|-----------------------|----------|
| Pause Scheduling | Yes | No | `spec.unschedulable=true` | Resume Scheduling |
| Drain | Yes | Yes | `spec.unschedulable=true`, plus a Drain operation; the Node Agent then writes `spec.drainRequests` on Tasks | undrain to end the drain, then Resume Scheduling or recover to restore node scheduling; Tasks stopped by the drain resume only when their Job is started explicitly |

Drain does not call the Kubernetes eviction API to delete Pods directly. The Node Agent identifies Tasks whose Pods are actually scheduled to the node and whose ownership can be proven, writes a one-shot `spec.drainRequests` entry on each, and the Task Agent stops that Task's root workload and reports the observation.

### Requesting a drain

- REST endpoint: `POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/drain?namespace=<ns>` (admin-only)
- Requests a `Drain` operation and sets `spec.unschedulable = true`. If an unfinished Drain already exists, the endpoint reuses its operation ID and returns it as `operationId` without appending another operation, so UI retries and concurrent duplicate requests converge on the same action. A new operation is created only when every existing Drain is complete
- The Gateway bounds `spec.operations` to 32 entries. At that limit, a request that would create another operation fails with `409 Conflict`; an idempotent retry that reuses an unfinished Drain still succeeds. Use **undrain** or **recover** to remove completed operations before requesting a new Drain
- Every entry in `spec.operations` must carry a non-empty `id` and a `type` of either `Drain` or `EnterMaintenance`. The API server rejects anything else, so a malformed operation never reaches the controllers to be silently ignored
- For every Task with a Pod on the Node, the Agent records a `spec.drainRequests` entry. The Task Agent stops that Task's root workload and reports `WaitingForReschedule`. The Agent writes at most 32 DrainRequest entries per Task; recording an already-present request remains a successful no-op at the limit
- `spec.drainRequests` is a projection of the Node's current Drain operations, not a permanent user intent. When a Drain operation leaves `spec.operations` through **undrain** or **recover**, the Agent removes the corresponding request, but a Task stopped by the drain does not resume on its own: the stop markers written by the Node Controller keep it suspended until an operator starts its Job explicitly (or unsuspends that Task). Deleting the Node releases the requests and clears the stop markers together, so an offline Agent or a deleted Node cannot leave Tasks permanently stopped
- Deleting the Node (`DELETE /api/v1/rlinf.io/v1alpha1/nodes/{name}`) also releases its `spec.drainRequests` from affected Tasks before deleting the object, so deleting a Node while its Agent is offline cannot leave Tasks permanently stopped
- `spec.drainRequests` is owned exclusively by the Node Agent. Entries present in a Job or Workflow Task template are ignored when the Job controller materializes Tasks, so cloning or restoring a Job never carries a stale Drain request into new Tasks
- A completed Drain remains in `spec.operations` until an operator removes it, so affected Tasks stay stopped while the Node is still drained. While it remains in `spec.operations`, a completed operation stays completed: resuming scheduling does not recompute it as pending and restart the drain

### Observing drain progress

The Node Controller publishes bounded progress for each Drain operation in `status.drainOperations`:

| Field | Meaning |
|-------|---------|
| `operationID` | ID of the Drain operation, matching `spec.operations[].id` |
| `waiting` | Number of Tasks that reported `WaitingForReschedule` for the current generation |
| `blocked` | Number of Tasks with no current-generation observation, or with state `Blocked` |
| `completed` | Whether the operation can be considered complete |

- When at least one Task has received a DrainRequest for the operation, `completed` becomes true only when `blocked=0`; `waiting` does not block completion because the corresponding root workload has already stopped
- When no Task has received a DrainRequest yet, the Node Controller consults the Agent-reported `status.activeWorkloads`: the operation is not complete while the Agent has not reported a workload snapshot; `RLarkManaged=0` means the node genuinely has no RLark workloads; `RLarkManaged>0` means the Agent has not dispatched requests yet
- The `Draining` condition reason summarizes the overall state: `DrainRequested` (True, waiting for Task observations), `DrainBlocked` (True, Tasks are still blocked), `DrainComplete` (False, all complete), and `NoDrainRequest` (False, no Drain operation)
- `status.phase` is `Draining` while an incomplete Drain operation exists; after completion it falls back to `Cordoned` because Drain also sets `spec.unschedulable=true`
- On the Task side, `spec.drainRequests` is the one-shot request written by the Node Agent (with `operationID`, `nodeUID`, and `nodeName`), and `status.drainRequests` is the Task Host's observation. `WaitingForReschedule` means the root workload has stopped and is waiting to be placed again; it does not mean the Task has moved to another node

```bash
# Drain progress on the Node
kubectl -n <agent-namespace> get nodes.rlinf.io <name> \
  -o jsonpath='{.status.drainOperations}'

# Draining condition
kubectl -n <agent-namespace> get nodes.rlinf.io <name> \
  -o jsonpath='{.status.conditions[?(@.type=="Draining")]}'

# Drain requests and observations on the Task
kubectl -n <agent-namespace> get tasks.rlinf.io <task> \
  -o jsonpath='{.spec.drainRequests}{"\n"}{.status.drainRequests}'
```

### Ending a drain (undrain)

- REST endpoint: `POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/undrain?namespace=<ns>` (admin-only)
- Removes all Drain operations from `spec.operations` while preserving `EnterMaintenance`; it does not set `spec.unschedulable` to false
- Idempotent: when the Node has no Drain operation, it returns the current object without mutating it
- Actual effect: undrain only removes the management-plane Drain desired state and releases `spec.drainRequests`. It does not resume drained Tasks and does not trigger automatic rescheduling. The `NodeDrainStoppedAnnotation` / `NodeDrainSuspendedAnnotation` markers written by the Node Controller stay in place, so the Tasks remain suspended until an operator starts their Job explicitly (or unsuspends that Task)
- After the requests are released, the node still has `spec.unschedulable=true`. To bring Tasks back to that node, follow with **uncordon** or use **recover** directly, then start the corresponding Job; to move Tasks to other nodes, first confirm cluster capacity, node selectors, and taints, then start the Job

### Restoring the node after a drain

#### Resume Scheduling

- REST endpoint: `POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/uncordon?namespace=<ns>` (admin-only)
- Equivalent kubectl: `kubectl -n <agent-namespace> patch nodes.rlinf.io <name> --type merge -p '{"spec":{"unschedulable":false}}'`
- Sets `spec.unschedulable = false` so new workloads can be placed again
- Removes all Drain operations from `spec.operations` (preserving `EnterMaintenance`) and releases the corresponding `spec.drainRequests`, but Tasks stopped by the drain do not resume automatically: their `NodeDrainStoppedAnnotation` / `NodeDrainSuspendedAnnotation` markers stay in place until the Job is started explicitly
- Use **Recover** below to clear the cordon flag and maintenance operations together
- Verify the node is healthy before resuming scheduling

#### Fault Recovery after Pause Scheduling or Drain

- REST endpoint: `POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/recover?namespace=<ns>` (admin-only)
- One-shot recovery: removes all `Drain` and `EnterMaintenance` operations from `spec.operations` and sets `spec.unschedulable = false`
- Tasks stopped by a drain do not resume automatically: their stop markers stay in place until their Job is started explicitly
- Idempotent: a node that is already schedulable with no drain operations returns successfully without mutating the resource
- Typical workflow: pause scheduling → drain → repair hardware/software → **recover**

## Unmanaging a Node

Unmanaging (取消纳管) is rejected with `409 Conflict` while any Task's `status.observedNodes` still contains the node, regardless of which entry point is used:

- `DELETE /api/v1/rlinf.io/v1alpha1/nodes/{name}?namespace=<ns>` (admin-only) — deletes the management-plane Node CR
- `POST /api/v1/data-plane-nodes/{agent_id}/nodes/{node_name}/unmanage` (admin-only) — removes the `rlark.io/enabled` label from the data-plane Kubernetes Node so the Agent stops reporting it

Drain the node first and wait until all tasks are rescheduled or stopped (the `Draining` condition reaches reason `DrainComplete`). A node with no observed tasks can be unmanaged directly. The rejection response lists the offending Task names. The node must also be unable to receive new tasks: a connected node has to be cordoned (`spec.unschedulable=true`) first, while a node whose Agent is not connected is exempt because the controller reports it `Offline` with `Schedulable=False`, so no new tasks can be placed on it and an unreachable node stays removable.

The administrator console applies the same two prerequisites before enabling its Unmanage action and reads the Agent-reported `status.activeWorkloads.rlarkManaged` to decide whether the node still carries RLark workloads. That counter excludes non-RLark system Pods, so a node running only platform workloads remains eligible once cordoned. The server-side Task check is still authoritative: if the console enables the action but the node is referenced by a Task, the request is rejected with `409 Conflict`.

The delete entry point releases every `spec.drainRequests` entry that targets the node from affected Tasks before deleting the CR, so those Tasks resume even when the Node Agent is offline and can no longer reconcile the node. As a last-resort fallback, the control plane adds the `rlark.io/node-drain-request-cleanup` finalizer to every Node: if the object is deleted through another path, such as `kubectl delete`, the finalizer performs the same release before deletion completes. This fallback does not depend on the Gateway or the Node Agent being online.

When the label-removal entry point is used, the Agent stops reporting the node and deletes the management-plane Node CR after one confirmation sweep (about 30–36 seconds; the sweep interval is jittered by up to 20% so Agents restarted together do not list management Nodes in lockstep). If the local Kubernetes Node disappears entirely, the Agent waits about two minutes before deleting the CR so that a Node re-created with the same name is not treated as removed. Only CRs the Agent has reported at least once are eligible, and the Agent never clears finalizers owned by other controllers. If such a controller is not running, the CR remains in `Terminating` until that controller completes its cleanup.

## Node Labels and Managed Metadata

- Administrators can add custom labels to nodes for organization; labels are data-plane owned and used by users for nodeSelector in job configuration
- Administrator metadata is stored as annotations on the RLark Node CR and is not overwritten by the data plane; annotations take precedence over legacy labels carrying the same key
- Common metadata: `rlark.io/node-category-{cloud,edge,robot}` (annotations), GPU model, device model, location

| Key | Values | Description |
|-----|--------|-------------|
| `rlark.io/node-category-{cloud,edge,robot}` | `true` | Node type category (annotation on the Node CR; multiple categories allowed) |
| `rlark.io/node-category` | `cloud`, `edge`, `robot`, `other` | Legacy comma-separated category value, read as a fallback from labels or annotations |
| `rlark.io/gpu-model` | `A100`, `V100`, `T4`, etc. | GPU model (cloud nodes, annotation on the Node CR). Making a cluster and joining a machine over SSH write the model `nvidia-smi` reports; an administrator may change it, and running that stage again writes the machine's again |
| `rlark.io/device-model` | `franka`, `ur5`, `realsense`, etc. | Embodied device model (annotation on the Node CR) |
| `rlark.io/city` | Any | Physical location (annotation on the Node CR) |

## Inspecting Node Resources

Open the administrator console → Nodes to view and manage nodes:

> **Screenshot note:** Screenshots are from an example environment. Resource names and data are illustrative; your environment will differ.

![Node detail](../images/ui/first-login-node-detail.png)

Node details include:
- Scheduling status (schedulable / scheduling paused), independent from connection and readiness
- Connection and readiness conditions, plus the Agent-reported active-workload summary
- Pause Scheduling operation time and operator when the management API/audit integration records them
- Node type, access mode, OS, architecture
- Agent version
- Resource usage: CPU, memory, disk, GPU, and embodied-device resources
- Disk warnings when usage reaches 90% or kubelet reports `DiskPressure=True`
- Associated jobs running on the node

## Site Nodes

The administrator console's **Site Nodes** page is a bounded content column (1480px) centered on wide screens. **Add node** is in the toolbar, and the status tabs are quiet underline tabs showing the All, Bound, Offline, Conflict, and Retired counts. The toolbar searches node names and UIDs, filters by member cluster, refreshes data, and opens recent node operations for the selected cluster. Each cluster with robots has its own section headed by the cluster name and a mono stat line (drivers ready, camera issues, online): its control-plane node is a compact row and its robots are camera-wall tiles in the same section. A robot tile puts the picture first: identity, status, verification tags, desired and current power, and the controls that fit the current state (start or stop the driver, power on or off, home and its stop) sit directly on the large camera view; the smaller views sit in a strip under it with a slow preview refreshed every five seconds, and a tile with a power fault, an e-stop, a failed self-check, or maintenance gets an amber ring. A power or driver command shows that it is being sent and then whether the Gateway accepted it; the desired state changes at once and the robot catches up on its next report, with a wait explained in its Node's `rlark.io/power` annotation. The tile's current power also shows a hardware fault or an unreadable vendor monitor instead of leaving the value blank, and the open detail shows the Node's `rlark.io/power` annotation when the power service reports one, so a blocked pose can be traced. Home (the initial pose) is one press, with nothing to hold: for one robot it starts at once; for two or more a dialog lists which move, which cannot and why, with the focus on Cancel, and exactly the listed robots that can move are sent one request. Once started the movement goes on even if the page is closed; the software sees no people or objects, so clear the area and keep a hand on the emergency stop. Stop is on every tile and in the detail, and Stop all is always on the page (inside a dialog or a confirmation while one is open): it asks nothing, ignores filters and selection, gives up home requests still on their way and then stops every robot RLark holds that has a Node and is not retired with one request; it is red while a robot moves or may have started, and names each robot whose stop is unconfirmed as one whose emergency stop must be pressed. A tile says moving, at home, stopped (why), did not arrive, or does not stop (until the robot is seen at rest or its driver is off; home is refused meanwhile); a movement that does not change for 15 seconds reads "Unknown state: press the emergency stop". A foreseen self-collision (vendor code 16200000) shows its code and says to drag the arms apart first. Power for several robots is also one request written to all of them at once; the power buttons stay available while an earlier request is unanswered, and the later request stands. Selecting robots exposes the existing bulk power and pose controls. Other clusters are quiet row lists below with icon, name, admission state, a dot status word, and mono facts per row, separated by hairlines. Every detail starts collapsed, and only one detail is open at a time; the detail opens as a dialog over the page, so it never stretches or moves the tiles and rows. The tile grid becomes one column on phones.

**Open details** opens the station in a dialog over the page instead of a drawer or an in-card tab; the tiles and rows stay where they are. It places identity, network and admission, and conditions side by side; a robot's dialog adds its power and driver actions and a live four-camera strip. Escape or the close button closes it, and clicking the dimmed area outside does not. A conflict record shows both the UID recorded for it and the UID currently reported under the name. Copyable identity and connection values include the node UID, WireGuard public key, tunnel address, and SSH host fingerprint. Reissue, revoke, and eligible **Delete record** actions are in the panel header, with the reason shown when an action is unavailable. Clicking a camera opens an enlarged preview and returns focus to that camera button when it closes; Escape closes the details and returns focus to the expand button. Deleting the record does not remove a node that still reports under the name, which registers again with its next report. The **Admission records** section lists code and SSH admissions and their state, issuer, issue/expiry times, WireGuard key, and tunnel address. It supports reissuing records, revoking a code that has not been used, clearing a redeemed unfinished join to start over, and opening an SSH join record. The code itself is not stored or shown again after issuance.

## Removing a Node

Removing a node takes it out of its cluster and returns the machine to a state where it can join again. It is not the same as cordoning the node, and it is not the same as deleting a site-node record.

RLark records the removal as a `NodeOperation` with action `Remove`. The operation runs through these stages: check, power off a robot, drain, leave the tunnel, reset the machine, delete the Node, and verify. The control plane owns the operation, not the browser:

- Closing the confirmation drawer or navigating to another admin page does not stop the removal. A task card shows the current stage while it runs.
- The node list marks the node as removing, and the row and detail view show the stage. Reloading the page restores progress from the `NodeOperation` list.
- If a stage fails, the operation stops in `Blocked` with the reason from its `Progressing` condition. A `Blocked` operation is terminal: the controller does not retry it automatically. Retry starts a new attempt with a new request ID. After an uncertain request, the console reuses the same request ID, so retrying cannot create a duplicate operation.
- A member cluster API that cannot be reached is recorded as `Blocked` with reason `MemberClusterUnreachable` after the member API timeout; the operation does not stay `Running` forever.
- A node whose kubelet stopped reporting is treated as reset even when an earlier reset Pod is still `Pending` on it. The machine clears what it kept when it joins again, so the removal proceeds instead of waiting on a Pod that cannot run.
- Only one removal per node may be Pending or Running. A second request for the same node is rejected with `409 NODE_OPERATION_IN_PROGRESS` and the name of the operation already running. Once the operation reaches `Blocked` or `Failed`, or succeeds, a new removal or retry may be started.
- A control-plane node cannot be removed: its cluster would end with it. A removal may stop RLark tasks on the node; the owning Jobs restart them elsewhere.
- If the machine cannot be reached, its old installation is cleared when it joins again. After removal RLark may no longer reach it, so it may need to join from the machine itself.

The centered confirmation dialog summarizes the node and cluster, shows the node status, type, and IP when available, and lists the removal steps and up to six workloads that will stop. It separately warns when the site Hub has not recently observed the machine or when RLark cannot verify the node UID and will remove by name. Preflight errors can be retried from the dialog. After confirmation, the control-plane-owned operation continues independently of the browser and remains visible in the task center. Deleting a site-node record is a separate action, available only when its node was removed, is in `Conflict`, or has no Node.

## Joining a Node

In Administrator Console → Site Nodes → Add node, choose a target cluster, then use the method tabs to pick discovery, SSH, or a join code. The machine list groups source and type filters (hiding type filters when viewing Manual rows). A machine that cannot join shows the reason beside its status.

- Select **Start scan** in the workspace header to discover machines at the target cluster’s site. The list shows unjoined machines reported by the latest scan within the last ten minutes. In-progress joins stay visible. Click **Join** on a row to open the confirmation dialog for that machine, or tick rows (or the column header select-all checkbox) and select **Join selected machines** for a batch join. The dialog lists each machine with its address and MAC and takes a number for it (a robot: the last three digits of its SN); the node and the Station are named by it, an empty one takes the first free number, and a taken number is shown on the machine, which can then be ticked again with another. Machines no class recognises can be joined together as Robots under the NodeClass selected in the dialog; ticking them accepts their scanned host keys, so check each by its MAC. The dialog groups Robot selections by NodeClass, shows whether the Orin entry-device password is configured, and accepts an x86 login password and an optional sudo password. An empty x86 field keeps the stored class credential; a typed value replaces and saves it. The dialog writes the class credentials first, then admits the machines. The passwords are class credentials, not one-time secrets, and RLark never shows their values.
- Manual rows are SSH joins that are running or stopped; **Open SSH record** selects that record in the SSH method. **Add computer/GPU** opens the SSH form. A submitted SSH join appears under Manual. Expand **Advanced settings** in the SSH form to set the node name, SSH port, and public tunnel endpoint. The node name defaults to the machine hostname and SSH defaults to port 22. Leaving the tunnel endpoint blank uses the machine IP and UDP port 51820.
- In the **Join code** form, selecting Robot displays the required robot model and profile (NodeClass) fields directly in the main form. Expand **Advanced settings** for the optional robot ID (derived from the node name when left blank), **Network** (pinned tunnel address and uplink gateway), and **Scheduling** (labels and taints), with format errors shown below the affected field. For an ordinary Linux server, choose **Server** and enter a node name to issue a code using the default site settings. The machine needs access to the Station API and permission to run sudo. Check node readiness and GPU allocatable resources separately after joining.
- The operations rail follows batch, SSH, and code joins independently of the browser. At wide widths (`>= 1380px`) it sits as a sticky right-hand column; at narrower widths it follows the workspace. SSH retry and cleanup stay on the SSH record, and a waiting code can be revoked. A failed record has **Clear record**: a stopped batch join or change of hands is withdrawn (`POST /api/v1/station/machines/{name}/withdraw`; a robot that is a node stays one, held as before), a scanned server is cleared from its SSH record, and an expired code is cleared by removing its name, which takes no node: RLark deletes the admission of a name that neither a Node nor a Machine uses any more. Server-side joins continue when the page is left.

Worker node installation requires at least 10% free on the filesystem containing `/var/lib` after reserving space for new node volumes. With dedicated volumes configured for both kubelet and containerd, that filesystem must have room for the volumes. Kubelet applies its own runtime disk-pressure thresholds.

## Site Discovery Settings

Open **Administrator Console → Site Nodes → Discovery Settings** (`/admin/stations/network`), or select **Discovery Settings** from the **Add node** header. The page is administrator-only: the Gateway rejects reading, saving, and starting scans with `403`, and the console shows a read-only notice. A `404` means the site network has yet to be initialized.

The site selector sits above the editor and shows each site’s configuration status and unsaved draft indicator. A site linked to one cluster uses the name shown in Cluster Management and keeps its site identifier visible. A site linked to several clusters uses the site identifier as its heading. Select **Start scan** in the editor header to run one scan using the saved settings. The form groups **Scan scope** and **Management connection** into two clean sections. **Unclassified SSH candidates** under Scan scope clearly indicates **On / Off** and expands to configure options. **Discard changes** and the primary **Save settings** button sit at the bottom.

The scan shows how many Hubs have reported, including failures or timeouts. It continues after leaving the page. Retry once it finishes or times out after five minutes. Unreachable paths and pending configuration appear above the form. The **Network status and diagnostics** bar below the editor surfaces network readiness, connectivity, and configuration generation at a glance; expand it for site and model details, scope limits, and recent activity.

Discovery runs on request. Enter 1–8 unique additional IPv4 prefixes from `/22` to `/32`. Hubs also scan directly connected private networks. The management-plane dial-out Hub connects to the relay, while the enrolled Hubs with discovery configured at the selected site run the scan. Settings typically take effect in about 30 seconds, and existing Machine records are retained.

Apply the updated Machine CRD and upgrade the Gateway, Station API, station-controller, and all scanning station-gateway instances before using this workflow. Older Hubs keep probing on their configured cadence until upgraded. Existing discovery settings and their interval remain readable for rollout compatibility.

A known SSH host fingerprint can identify a device as a robot by matching a registered NodeClass, such as S1U. With **Unclassified SSH candidates** enabled, an unmatched SSH host can appear as **Unclassified**. An SSH endpoint alone does not establish the device type. Choose Robot or Server when joining, or use SSH or a join code directly.

## Using the UI

Administrator Console → Nodes → Select a node → Toggle scheduling or edit labels.

## Using the API

```bash
# Pause Scheduling on an RLark Node CR. Namespace placement is explicit; do not patch the
# Kubernetes built-in Node resource by accident.
kubectl -n <agent-namespace> patch nodes.rlinf.io <name> --type merge \
  -p '{"spec":{"unschedulable":true}}'

# Resume Scheduling
kubectl -n <agent-namespace> patch nodes.rlinf.io <name> --type merge \
  -p '{"spec":{"unschedulable":false}}'

# Set node categories (annotations on the RLark Node CR)
kubectl -n <agent-namespace> annotate nodes.rlinf.io <name> \
  rlark.io/node-category-cloud=true

# List RLark Node CRs by category (annotations cannot be used as a label selector)
kubectl -n <agent-namespace> get nodes.rlinf.io -o json \
  | jq -r '.items[] | select(.metadata.annotations["rlark.io/node-category-cloud"]=="true") | .metadata.name'
```

`status.phase` is an operational overview only. Before placing work, require the controller-written `Schedulable=True` condition and compatible `status.capabilities`; the Node Controller derives `Schedulable` from `spec.unschedulable`, `AgentConnected`, `Ready`, and `ResourcePressure`, and the Job scheduler and console consume that condition. Do not schedule from Phase or from individual conditions alone. A Node with scheduling paused can remain connected and ready. `Degraded=True` identifies resource pressure or a failed capability for operator review; resource pressure keeps the Node `Ready`, but `ResourcePressure=True` makes `Schedulable=False`, so the Node receives no new placement while existing workloads keep running. `KubernetesCordoned` is an observation rather than a decision: it reports the Agent-observed `spec.unschedulable` of the local Kubernetes Node, a field RLark never writes. `KubernetesCordoned=True` means the node was cordoned outside RLark, so the Kubernetes scheduler already excludes every Pod on it while `Schedulable` stays `True` because RLark's own placement intent is unchanged.

## Network observability

Open **Administration → Cluster management → Network observability**. Select a cluster, node, or path to inspect TCP forwarding, diagnostic round-trip time, and response misses. The overview displays separate coverage for business and probes. Paths are directional, so the reverse direction has its own samples. A missing sample is displayed separately from a zero-traffic window.

Business coverage measures explicitly configured destinations. The probe reports application RTT separately from connection setup. Unreachable paths contribute to response misses and appear as anomalies alongside sustained timeouts and degraded paths. A stopped echo workload shows as unknown with reason `target_unavailable` and is not counted as an anomaly.

The global topology uses the live node view through 24 nodes and 80 paths. Above either limit it uses the existing cluster aggregation, while selecting a cluster or node continues to open the directed source-by-destination matrix with the selected cluster first. The path table shows separate **Probe** and **Business** freshness columns, RTT P95, and connection setup P95 from probe samples. Missing connection P95 is shown as an em dash.
