# Robot host monitoring pilot

[中文](hardware-monitoring.zh.md) · [Release procedure](release.md)

The external [exporter](../addons/catalog/hardware-exporter/addon.yaml) and [Prometheus](../addons/catalog/hardware-prometheus/addon.yaml) packages are independent of s1u-robot. Publish both v0.1.2 packages through the reviewed release catalog. Build the Gateway with the summary route and the matching CLI. The robot application image is unchanged. Prometheus has no public metrics port.

1. Confirm the site and idle Linux amd64 node against current RLark and member inventories. Require no Run, claim, handover or pending data. Validate a unique list of current triples `node:memberUID:managementUID` separated by semicolons as the identical targets parameter for both packages. Node names must be DNS labels up to 60 characters. Check that /etc/hostname is on the same filesystem as / and the three host proc files are readable by UID 65534. Never expand by wildcard. Recheck after replacement and explicitly update both packages.
2. Have the storage owner prepare an exclusive, bounded 10 GiB filesystem mounted persistently at /var/lib/rlark/hardware-tsdb on server008. Verify the mount after restart and write access for 65534. Do not use an ordinary directory on the host root, a shared data volume or a pre-existing claim. [Local PV](../addons/monitoring/volume.yaml) capacity alone does not enforce a quota. Require the PVC to be Bound. Local RWO has no automatic failover.
3. Restrict writes to rlark-system and service proxy privileges to trusted operators. Review [network policies](../addons/monitoring/network.yaml) before installation. Verify the API proxy source 10.254.240.1/32 on this site. Reject overlapping allow policies. Confirm a normal Pod cannot access either service, including via Pod IP. NetworkPolicy cannot isolate privileged or host-network clients. Verify these checks in isolation before rollout and repeat on site.
4. Set server to server008. Use the release procedure, preview rendered manifests, install policies and storage before workloads. Verify scrape success, recreate the test Prometheus Pod and compare an earlier sample via the authorized proxy. Scrapes run every 15 seconds with a 4 second timeout. Retention limits are 24 hours and 5 GB, whichever triggers first. Allow extra disk for WAL and compaction.
5. Use `rlarkctl robot hardware s1u-047 --namespace rlark-robot-s1u-01` after upgrading Gateway. Only admin and the fleet-dashboard operator service account with node access can request up to 100 distinct nodes in one namespace. Fixed query only. CPU averages busy cores over one minute, memory uses available bytes and root disk uses free bytes. Unknown fields are null. Missing, mismatched member UID or expired samples (>120 s) are omitted. Fleet also checks the management UID. Retry a 503 on the next poll.
6. Pilot one node for 24 hours. Check against host readings (CPU within 5 percentage points, memory and disk within 2). Enable Fleet admins first, then site collectors. Expand to 3, 10, then eligible nodes after a full shift per batch, at least 99% successful scrapes, no new control timeouts, restarts or dropped frames and at most 10% p95 regression. On failure clear Fleet targets, revert packages through the release procedure, keep isolation and retain the PV and claim. Verify identity and prior samples before recovery.

v0.1.2 uses the site registry at registry.rlark.internal:5443/rlark/monitoring. Mirror the linux/amd64 manifests of prom/node-exporter v1.9.1 and prom/prometheus v3.5.0 without changing their digests before installation. Verify against the pinned digests in the manifests. Direct Docker Hub access is unnecessary.

## Site inventory

The 47-node release supersedes the staged expansion above. Offline nodes remain desired until verified after reconnection. Site members see only authorized summaries. Run the commands below at repository root using the member cluster and authenticated rlarkctl. Supply the identical targets value to both v0.1.2 packages. Replacements require identity and digest review. Save the previous values and restore both via the release procedure for rollback, retaining storage.
```bash
work=$(mktemp -d)
kubectl --kubeconfig ~/.kube/robot-s1u-01.yaml get nodes -o json > "$work/member.json"
rlarkctl node list --namespace rlark-robot-s1u-01 -o json > "$work/management.json"
python3 astribot/addons/monitoring/targets.py astribot/addons/monitoring/office.json "$work/member.json" "$work/management.json"
```

Sample age starts at the successful scrape timestamp. A failing latest scrape suppresses the node.

## CPU packages and node history

Open a robot under Stations and select **Hardware** in the detail dialog. Overview retains camera and enrollment controls. Administrators can switch between CPU, CPU package temperature, memory and root filesystem. Hour ranges 1, 6 and 24 use 15, 60 and 300 second steps. A blank interval is missing data. Retention limits still apply. The one-minute CPU average and logical CPU rows refresh every 15 seconds. CPU indices are OS logical IDs, not physical cores.

Both v0.1.2 packages use the existing pinned images. Confirm that the exporter can read the existing sysfs thermal zone type, mode, policy and temp as its unprivileged UID. Only x86_pkg_temp enters Prometheus. The summary adds temperature in Celsius (hottest package) and cores keyed by logical ID. No sensor means no reading, never substitute NVMe or Orin. No extra host mounts. Apply the updated scrape configuration and exporter through the release process, check the original three metrics and compare the new reading with the host. Temperature history starts at the first successful scrape. Keep the TSDB volume on rollback.

The Gateway, CLI, UI, public Nginx and Caddy rules must be updated together for browser access. Check with `rlarkctl robot hardware-history s1u-047 --namespace rlark-robot-s1u-01 --metric temperature --hours 24`. The admin-only GET sibling hardware-history validates the current member UID, accepts only fixed metrics and windows and returns start, step and nullable values. No arbitrary PromQL. The Fleet service account keeps summary-only access. Verify public guest denial, link activation, gaps, node replacement and recovery before wider rollout.
