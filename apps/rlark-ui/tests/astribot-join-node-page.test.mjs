import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { bilingual } from "../dist/test/astribot/i18n.js";
import { robotIDOfNode } from "../dist/test/astribot/lib/joinForm.js";
import { joinCodeRequest, newJoinCodeForm, readJoinCodeForm } from "../dist/test/astribot/lib/joinCodeForm.js";
import { findAll, hookRuntime, jsxRuntime, loadPage, withParts } from "./astribot/hooks.mjs";

const joinFiles = [
  "JoinNode.tsx",
  "UnjoinedMachines.tsx",
  "UnjoinedMachinesPanel.tsx",
  "useTickedMachines.ts",
  "UnjoinedMachineFilters.tsx",
  "UnjoinedMachineSelection.tsx",
  "UnjoinedMachineRows.tsx",
  "useUnjoinedMachines.ts",
  "../lib/machineSelection.ts",
  "ClassCredentialsPanel.tsx",
  "SSHJoin.tsx",
  "SSHJoinForm.tsx",
  "JoinCode.tsx",
  "JoinCodeFields.tsx",
  "JoinCodeAdvanced.tsx",
  "../lib/joinCodeForm.ts",
  "JoinOperationRail.tsx",
  "JoinOperationRow.tsx",
  "../lib/joinOperations.ts",
  "JoinMethodShared.tsx",
];
const page = (await Promise.all(joinFiles.map((f) => readFile(new URL(`../src/astribot/pages/${f}`, import.meta.url), "utf8")))).join("\n");
const styles = [
  await readFile(new URL("../src/astribot/styles/forms.css", import.meta.url), "utf8"),
  ...(await Promise.all([
    "JoinNode.css",
    "UnjoinedMachines.css",
    "UnjoinedMachineRows.css",
    "ClassCredentialsPanel.css",
    "JoinOperationRail.css",
    "JoinMethods.css",
    "IssuedJoinCode.css",
  ].map((f) => readFile(new URL(`../src/astribot/pages/${f}`, import.meta.url), "utf8")))),
].join("\n");
const dialog = (await Promise.all([
  readFile(new URL("../src/astribot/pages/JoinMachinesDialog.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/NodeDialog.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/Modal.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/JoinMachinesFields.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/JoinMachinesCredentials.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/JoinMachinesFeedback.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useJoinMachinesForm.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useJoinMachinesSubmit.ts", import.meta.url), "utf8"),
])).join("\n");
const dialogStyles = await readFile(new URL("../src/astribot/pages/JoinMachinesDialog.css", import.meta.url), "utf8");

test("the join page is a compact toolbar and one full-width workspace", () => {
  assert.match(page, /className="astribot-page-head join-page-head"/);
  assert.match(page, /className="join-toolbar"/);
  assert.match(page, /className="join-method-tabs"/);
  assert.match(page, /<small>\{t\(\.\.\.note\)\}<\/small>/);
  assert.match(page, /className="join-machine-filters"/);
  assert.match(page, /className="join-machine-blocker"/);
  assert.match(page, /const scanned = scanJoinMachines\(list\?\.items \?\? \[\], clusterID, now, scanID\)/);
  assert.match(page, /<DiscoveryScanControl/);
  assert.doesNotMatch(page, /siteDiscovery\.intervalSeconds/);
  assert.match(page, /Unknown: t\("类型待确认", "Unclassified"\)/);
  assert.match(page, /open = accessOpen \?\? credentials === "missing"/);
  assert.match(page, /className="join-body"/);
  assert.match(page, /className="join-main"/);
  assert.match(page, /className="join-rail-wrap"/);
  assert.match(page, /className="join-machine-grid"/);
  assert.match(page, /className="join-machine-identity"/);
  assert.match(page, /className="join-machine-location"/);
  assert.match(page, /className="join-machine-reach"/);
  assert.match(page, /hasRegisteredRobotClass\(machine, (?:list\?\.classes \?\? \{\}|classes)\)/);
  assert.match(page, /reach && \([\s\S]*Orin \{t\("上联", "entry"\)\}[\s\S]*!reach && Boolean\(machine\.port\) && \([\s\S]*SSH ·/);
  assert.match(page, /className="join-machine-action"/);
  assert.match(page, /className={`join-selection-bar/);
  assert.doesNotMatch(page, /className="join-hero"/);
  assert.doesNotMatch(page, /className="join-stepper"/);
  assert.doesNotMatch(page, /join-step is-current/);
  assert.doesNotMatch(page, /join-machine-table/, "the old wide machine table is gone");
  assert.match(page, /<JoinMachinesDialog/);
});

test("the join page has real scanned and manual sources, and opens SSH records", () => {
  assert.match(page, /nodeJoinsApi\.list\(clusterID\)/);
  assert.match(page, /join-machine-filter/);
  assert.match(page, /添加普通电脑\/GPU/);
  assert.match(page, /onOpenSSHJoin/);
  assert.match(page, /打开 SSH 记录/);
});

test("the join page CSS is full width at desktop, uses valid tokens, and rows become cards on narrow screens", () => {
  for (const token of ["--accent", "--accent-bg", "--accent-ink", "--panel-soft", "--success", "--text-muted", "--border", "--text-secondary", "--amber"]) {
    assert.ok(!new RegExp(`var\\(${token}[),\\s]`).test(styles), `${token} is not defined in the production tokens`);
  }
  assert.match(styles, /\.astribot-form-page\s*\{[^}]*width: 100%[^}]*max-width: none/);
  assert.match(styles, /\.join-node-page \.join-body\s*\{[^}]*grid-template-columns: minmax\(0, 1fr\)/);
  assert.match(styles, /@media \(min-width: 1380px\)[\s\S]*\.join-node-page \.join-body\s*\{[^}]*360px/);
  assert.match(styles, /\.join-node-page \.join-machine-card\s*\{[^}]*grid-template-columns:/);
  assert.match(styles, /\.join-node-page \.join-selection-bar\s*\{/);
  assert.match(styles, /\.join-method-layout\s*\{[^}]*minmax\(0, 1fr\) 260px/);
  assert.match(styles, /\.join-node-page \.join-machine-card\s*\{[^}]*border-bottom/);
  assert.match(styles, /\.astribot-input-group :is\(input, select, textarea\)\s*\{[^}]*background-color:/);
  assert.match(page, /source !== "manual" && \(\s*<FilterGroup/);
  assert.match(page, /onJoin=\{\(\) => onJoin\(\[machine\]\)\}/);
});

test("rejoin opens the node's existing SSH record, or starts its form with the mapped values", () => {
  assert.match(page, /sshJoin\?: NodeJoinTarget/);
  assert.match(page, /selectedOperation\?: \{ record: string \};\s*prefill\?: NodeJoinTarget/);
  assert.match(page, /const sshInitial = sshJoinOnCluster \? sshJoin\?\.name : undefined/);
  assert.match(page, /const sshPrefill =\s*sshJoin && !sshJoin\.name && \(!sshJoin\.clusterID \|\| sshJoinOnCluster\)/);
  assert.match(page, /<SSHJoin[\s\S]*key=\{clusterID\}[\s\S]*initial=\{sshInitial\}[\s\S]*prefill=\{sshPrefill\}/);
  assert.match(page, /address: prefill\?\.address \?\? "",[\s\S]*user: prefill\?\.user \?\? "",[\s\S]*password: "",[\s\S]*sudoPassword: "",[\s\S]*port: prefill\?\.port \?\? "22",[\s\S]*nodeName: prefill\?\.nodeName \?\? ""/);
  assert.match(page, /const sshJoinOnCluster = sshJoin\?\.clusterID !== undefined && clusterID === sshJoin\.clusterID/);
});

test("the password dialog writes class credentials before admitting", () => {
  assert.match(dialog, /role="dialog"/);
  assert.match(dialog, /aria-modal="true"/);
  assert.match(dialog, /joinCredentialGroups\(\s*machines\s*\.map\(/);
  assert.match(dialog, /joinCredentialProblem\(groups, credentials, zh\)/);
  assert.match(dialog, /if \(!joining\.canSubmitMachines\(\)\)/);
  assert.match(dialog, /if \(validationError\) \{\s*setProblem\(validationError\);\s*return;\s*\}[\s\S]*?void run\(/);
  assert.match(dialog, /await saveClassPasswords\(form\);\s*const result = await machinesApi\.admit\(/);
  assert.ok(dialog.indexOf("!joining.canSubmitMachines()") < dialog.indexOf("machinesApi.setClassAccess"), "stale selection is rejected before writing credentials");
  assert.ok(dialog.indexOf("machinesApi.setClassAccess") < dialog.indexOf("machinesApi.admit"), "credentials are written before admit");
  assert.match(dialog, /if \(typed\?\.password\.trim\(\)\) await machinesApi\.setClassAccess\(group\.name, typed\);/);
  assert.match(dialog, /cluster_id: clusterID/);
  assert.match(dialog, /type="password"/);
  assert.doesNotMatch(dialog, /window\.location|URLSearchParams|new URL\(/);
  assert.match(dialogStyles, /\.modal\.join-machines-modal/);
  assert.match(dialogStyles, /@media \(max-width: 620px\)/);
});

test("SSH advanced settings are a closed disclosure with a stacked narrow layout", () => {
  const advanced = page.slice(page.indexOf("export function SSHJoin(")).match(/<details className="join-node-advanced join-form-advanced astribot-disclosure">([\s\S]*?)<\/details>/)?.[1];
  assert.ok(advanced);
  assert.match(advanced, /<JoinAdvancedSummary/);
  assert.match(styles, /\.join-form-advanced \.join-ssh-advanced-fields\s*\{[^}]*2fr[^}]*1fr/);
  assert.match(styles, /@media \(max-width: 760px\)\s*\{[\s\S]*\.join-form-advanced \.join-ssh-advanced-fields[\s\S]*grid-template-columns: minmax\(0, 1fr\)/);
});

test("join code shows required robot fields in the main form and keeps optional fields under advanced settings", async () => {
  const code = page.slice(page.indexOf("export function JoinCode("));
  const advancedStart = code.indexOf('<details className="join-node-advanced join-form-advanced astribot-disclosure" ref={advanced}>');
  const mainForm = code.slice(0, advancedStart);
  const advanced = await readFile(new URL("../src/astribot/pages/JoinCodeAdvanced.tsx", import.meta.url), "utf8");
  const details = advanced.match(/<details className="join-node-advanced join-form-advanced astribot-disclosure" ref=\{advanced\}>([\s\S]*?)<\/details>/)?.[1];
  assert.ok(advancedStart > 0 && details);
  assert.match(code, /<JoinCodeFields[\s\S]*<JoinCodeAdvanced/);
  assert.match(mainForm, /机器人型号 \*/);
  assert.match(mainForm, /机器人配置（NodeClass）\*/);
  assert.match(details, /<JoinAdvancedSummary zh=\{zh\} hint=\{advancedHint\}/);
  assert.match(details, /\{robot && <RobotIdentity [\s\S]*<NetworkFields [\s\S]*<SchedulingFields /);
  assert.match(advanced, /function AdvancedGroup\([\s\S]*?<fieldset[\s\S]*?<legend>\{legend\}<\/legend>/);
  assert.match(advanced, /function RobotIdentity\([\s\S]*?<AdvancedGroup legend=\{t\("机器人标识"/);
  assert.match(advanced, /<AdvancedGroup legend=\{t\("网络"[\s\S]*<AdvancedGroup legend=\{t\("节点调度"/);
  assert.match(code, /schedulingInvalid && advanced.current\) advanced.current.open = true/);
  assert.match(code, /发码前请选择机器人型号和配置/);
  assert.match(styles, /\.join-code-advanced-fields textarea\s*\{[^}]*resize: vertical/);
  assert.match(styles, /@media \(max-width: 760px\)\s*\{[\s\S]*\.join-form-advanced \.join-code-advanced-fields[\s\S]*grid-template-columns: minmax\(0, 1fr\)/);
});

test("a label or taint that cannot be read is named beside its field, which points to the help and the error", () => {
  const { react, render } = hookRuntime();
  const { JoinCodeAdvanced } = loadPage("JoinCodeAdvanced.tsx", {
    react, "react/jsx-runtime": jsxRuntime, "../i18n": { bilingual }, "../lib/joinForm": { robotIDOfNode },
    "./JoinMethodShared": { JoinAdvancedSummary: "summary" },
    "./AdvancedField": loadPage("AdvancedField.tsx", { "react/jsx-runtime": jsxRuntime }),
  });
  const changes = [];
  const form = { ...newJoinCodeForm, kind: "Server", labels: "zone=lab\nbroken", taints: "key=value:NoSchedule" };
  const tree = render(() => withParts(JoinCodeAdvanced({
    form, facts: readJoinCodeForm(form, {}), zh: false, onChange: (patch) => changes.push(patch),
  })));
  const [labels, taints] = findAll(tree, ({ type }) => type === "textarea").map(({ props }) => props);
  assert.deepEqual([labels["aria-invalid"], labels["aria-describedby"]], [true, "id-labels-help id-labels-error"]);
  assert.deepEqual([taints["aria-invalid"], taints["aria-describedby"]], [false, "id-taints-help"]);
  const alerts = findAll(tree, ({ props }) => props.role === "alert").map(({ props }) => [props.id, props.children]);
  assert.deepEqual(alerts, [["id-labels-error", "Invalid label: broken"]]);
  labels.onChange({ target: { value: "a=b" } });
  taints.onChange({ target: { value: "" } });
  assert.deepEqual(changes.map((patch) => JSON.stringify(patch)), ['{"labels":"a=b"}', '{"taints":""}']);
});

test("ordinary servers can issue a code without robot configuration", () => {
  const code = page.slice(page.indexOf("function useJoinCode("));
  assert.match(code, /\["Server", [^\]]*普通服务器/);
  assert.match(code, /const robotProfileMissing = robot &&/);
  assert.match(code, /!robotProfileMissing/);
  assert.match(code, /robot \? "s1u-09-x86" : "office-server-01"/);
  assert.match(code, /!robot[\s\S]*Station API[\s\S]*sudo/);
  assert.match(code, /machine: \{ category: "Server" as const \}/);
});

test("a failed join record is cleared by RLark: a stopped batch join is withdrawn, an expired code's record cleared", () => {
  assert.match(page, /clear: status === "failed" \? \(\) => machinesApi\.withdraw\(machine\.name\)/);
  assert.match(page, /clear: expired\s*\? \(\) => selfHealApi\.clearNodeRecord\(clusterID, admission\.node_name,/);
  assert.match(page, /\{t\("清除记录", "Clear record"\)\}/);
});

test("a robot's code carries its class, model and default labels, and a typed value replaces the default", () => {
  const classes = { s1u: { kind: "Robot", labels: { "rlark.io/robot-model": "s1u", zone: "lab" } } };
  const form = { ...newJoinCodeForm, nodeName: " s1u-09-x86 ", nodeClass: "s1u" };
  const request = (value) => joinCodeRequest("robots", value, readJoinCodeForm(value, classes));
  assert.deepEqual(request(form), {
    cluster_id: "robots",
    node_name: "s1u-09-x86",
    node_class: "s1u",
    machine: { category: "Robot", model: "s1u" },
    labels: { "rlark.io/robot-model": "s1u", zone: "lab", "rlark.io/node-category": "robot", "rlark.io/robot-id": "s1u-09" },
    taints: ["rlark.io/node-category=robot:NoSchedule"],
    ttl_seconds: 7200,
  });
  assert.deepEqual(request({ ...form, labels: "a=b", taints: "", site: " lab " }), {
    cluster_id: "robots", node_name: "s1u-09-x86", site: "lab", node_class: "s1u",
    machine: { category: "Robot", model: "s1u" }, labels: { a: "b" }, ttl_seconds: 7200,
  });
  assert.deepEqual(request({ ...newJoinCodeForm, kind: "Server", nodeName: "office", public: true }), {
    cluster_id: "robots", node_name: "office", machine: { category: "Server" }, ttl_seconds: 7200, public: true,
  });
});
