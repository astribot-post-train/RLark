import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { readStationCard } from "./read-station-card.mjs";

const page = (await Promise.all([
  readFile(new URL("../src/astribot/pages/Stations.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationsPage.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/stationView.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationOverlays.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsSelectionBar.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationsViewState.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationFilters.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationOverlays.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationsData.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/listAllStations.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/readAllPages.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useSiteNodes.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationAdmissions.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useRobotFleetToggles.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationFleet.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/stationFleetView.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/stationKpis.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationActions.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationRecordActions.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationListParts.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/stationCardControls.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsBodyParts.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationExpander.tsx", import.meta.url), "utf8"),
])).join("\n");
const operator = (await Promise.all([
  readFile(new URL("../src/astribot/station-operator/GuestStationsPage.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/GuestStationCards.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/main.tsx", import.meta.url), "utf8"),
])).join("\n");
// The frame the administrator's page shares with the robot operator's page.
const shared = (await Promise.all([
  readFile(new URL("../src/astribot/pages/StationsSharedView.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsTabsRow.tsx", import.meta.url), "utf8"),
])).join("\n");
const card = (await Promise.all([
  readFile(new URL("../src/astribot/pages/CameraWall.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/useCardMedia.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/CameraStrip.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/useCameraTransport.ts", import.meta.url), "utf8"),
  readStationCard(),
  readFile(new URL("../src/astribot/components/useCameraMjpegStream.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/useCameraSnapshots.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/liveFrames.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/cameraPreview.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/pollSerially.ts", import.meta.url), "utf8"),
])).join("\n");
const robotPowerLib = await readFile(new URL("../src/astribot/lib/robotPower.ts", import.meta.url), "utf8");
const panel = (await Promise.all([
  readFile(new URL("../src/astribot/pages/StationDetailHeader.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationRobotSection.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationMetadataColumns.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationDetailPanel.tsx", import.meta.url), "utf8"),
])).join("\n");
const dialog = (await Promise.all([
  readFile(new URL("../src/astribot/pages/CameraPreviewDialog.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/useCameraDialogMedia.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/cameraPreview.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/pollSerially.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/useModalDialog.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/useCameraTransport.ts", import.meta.url), "utf8"),
])).join("\n");
const dialogShell = (await Promise.all([
  readFile(new URL("../src/astribot/pages/StationDetailDialog.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/components/useModalDialog.ts", import.meta.url), "utf8"),
])).join("\n");
const fields = await readFile(new URL("../src/astribot/pages/StationFields.tsx", import.meta.url), "utf8");
const nodeLinks = await readFile(new URL("../src/astribot/components/NodeLinks.tsx", import.meta.url), "utf8");
const cardsIndex = await readFile(new URL("../src/astribot/pages/StationsCards.css", import.meta.url), "utf8");
const cardsStyles = (await Promise.all(
  [...cardsIndex.matchAll(/@import "\.\/([\w]+\.css)";/g)].map(([, file]) =>
    readFile(new URL(`../src/astribot/pages/${file}`, import.meta.url), "utf8")),
)).join("\n");
const selectionStyles = await readFile(new URL("../src/astribot/pages/StationsSelection.css", import.meta.url), "utf8");
const power = await readFile(new URL("../src/astribot/components/useRobotPower.ts", import.meta.url), "utf8");
const trackedRequests = await readFile(new URL("../src/astribot/components/useTrackedRequests.ts", import.meta.url), "utf8");
const controls = await readFile(new URL("../src/astribot/components/RobotControls.tsx", import.meta.url), "utf8");
const robotPose = await readFile(new URL("../src/astribot/components/useRobotPose.ts", import.meta.url), "utf8");
const table = await readFile(new URL("../src/astribot/pages/StationsTableView.tsx", import.meta.url), "utf8");
const restartHook = (await Promise.all([
  readFile(new URL("../src/astribot/components/useNodeRestart.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/nodeRestartText.ts", import.meta.url), "utf8"),
])).join("\n");
const restartLib = await readFile(new URL("../src/astribot/lib/nodeRestart.ts", import.meta.url), "utf8");
const stationDisplay = await readFile(new URL("../src/astribot/lib/stationDisplay.ts", import.meta.url), "utf8");
const stationsApi = await readFile(new URL("../src/astribot/api.ts", import.meta.url), "utf8");
const rejoinLib = await readFile(new URL("../src/astribot/lib/robotRejoin.ts", import.meta.url), "utf8");
const rejoinHook = await readFile(new URL("../src/astribot/components/useRobotRejoin.ts", import.meta.url), "utf8");
const rejoinRequest = await readFile(new URL("../src/astribot/lib/robotRejoinRequest.ts", import.meta.url), "utf8");

test("the site-node page keeps the toolbar and groups robot clusters apart in a bounded column", () => {
  assert.match(page, /<StationsSharedView/);
  // The operator entry has no app shell, so it mounts the shared view in the same main column.
  assert.match(operator, /<main className="main-area">\s*<StationsSharedView/);
  assert.match(shared, /className="page-content resource-page stations-page"/);
  assert.match(shared, /className="stations-frame"/);
  assert.match(shared, /className="stations-phase-tabs"/);
  assert.match(shared, /className="stations-toolbar"/);
  assert.match(shared, /className="stations-group stations-robot-group"/);
  assert.match(page, /<StationCardGroup\s+key=\{group\.id\}/);
  assert.match(page, /heading=\{page\.groupToggle\(group\)\}/);
  assert.match(page, /<StationGroup \{\.\.\.heading\}/);
  assert.match(page, /className="stations-table-clusters"/);
  assert.match(page, /<CardGrid/);
  assert.match(page, /<StationDetailPanel/);
  assert.match(page, /<CameraPreviewDialog/);
  assert.match(page, /<AdmissionRecords/);
  // The hero, the four summary cards and the station drawer are gone.
  assert.doesNotMatch(page, /stations-hero|stations-overview-grid|StationDrawer|stations-view-detail/);
  assert.doesNotMatch(page, /selectedID|drawerTrigger|drawerDeleteRequest/);
  // The wall is full-bleed: the shell's page gutters collapse and the column has no cap.
  assert.match(cardsStyles, /\.stations-page\.page-content { padding: 18px 12px 26px; }/);
  assert.match(cardsStyles, /\.stations-page \.stations-frame/);
  assert.match(cardsStyles, /max-width: none/);
  // Column counts follow the frame's real width, not the window's.
  assert.match(cardsStyles, /container-name: stations-frame/);
  assert.match(cardsStyles, /@container stations-frame \(max-width: 1160px\)/);
});

test("one station opens at a time and its detail opens as a dialog", () => {
  assert.match(page, /const \[openKey, setOpenKey\] = useState\(""\)/);
  assert.match(page, /expanded: overlayState\.openKey === report\.key,[\s\S]*?<StationCard\s[\s\S]*?expanded=\{station\.expanded\}/);
  assert.match(page, /aria-expanded=\{expanded\}/);
  assert.match(page, /const toggleOpen =/);
  assert.match(page, /const closePanel =/);
  assert.match(page, /focusExpander/);
  assert.match(page, /requestAnimationFrame/);
  // The old default-open pass and its multi-open Set are gone.
  assert.doesNotMatch(page, /defaultsApplied|toggledKeys|openKeys/);
  // The detail renders once, in a native dialog from the page, not inside the grid rows.
  assert.match(page, /<StationDetailDialog/);
  assert.doesNotMatch(page, /useGridColumns|opened && renderPanel/);
  assert.match(card, /aria-haspopup="dialog"/);
  assert.match(page, /aria-haspopup="dialog"/);
});

test("administrator details use the registered cluster identity and guest reads keep both identity fences", () => {
  assert.match(page, /const publicInventory = publicEdition\(\)/);
  assert.match(page, /publicInventory \? loadPublicInventory\(signal\) : loadManagedStations\(signal\)/);
  assert.match(page, /const loadPublicInventory = async[\s\S]*?setSiteDataState\("unavailable"\);\s*\};\s*const loadManagedStations/);
  assert.match(panel, /const bodyStateClusterID = cluster\?\.id \?\? station\.spec\.clusterID/);
  assert.match(panel, /robot && bodyStateClusterID && \(?\s*<StationBodyStatePanel[\s\S]*?clusterID=\{bodyStateClusterID\}\s*uid=\{station\.spec\.nodeUID\}/);
  assert.match(operator, /new URLSearchParams\(\{ cluster_id: detail\.spec\.clusterID, node_uid: detail\.spec\.nodeUID \}\)/);
});

test("a robot renders as a camera-wall tile and the control plane is a compact row", () => {
  assert.match(card, /function CameraWall/);
  assert.match(card, /IntersectionObserver/);
  assert.match(card, /visible && foreground && !expanded/);
  assert.match(card, /station-tile-media/);
  assert.match(card, /station-tile-main/);
  assert.match(card, /station-tile-overlay is-top/);
  // The picture keeps its whole lower edge: only the identity overlay is left, and state plus controls sit in a
  // dock that follows the media (main camera and strip) instead of covering it.
  assert.doesNotMatch(card, /station-tile-overlay is-bottom/);
  assert.doesNotMatch(card, /overlayBottom/);
  assert.match(card, /<footer className="station-tile-dock">/);
  assert.match(card, /station-tile-dock-status/);
  assert.match(card, /placeholder=\{placeholder\}\s+overlayTop=\{[\s\S]*?<StationTileOverlay\s[^>]*\/>\s*\)\}\s*\/>\s*<footer className="station-tile-dock">/);
  assert.match(card, /station-tile-strip/);
  assert.match(card, /station-camera-state/);
  // Camera frames stay clickable and enlarge; they never expand the tile.
  assert.match(card, /onZoom\(big\.view, event\.currentTarget\)/);
  assert.match(card, /onZoom\(cell\.view, event\.currentTarget\)/);
  assert.match(card, /aria-haspopup="dialog"/);
  // The identity overlay carries the details entry, labelled in words rather than an icon alone; the id, the
  // expanded state and the control target are unchanged, so focus can still return to it.
  assert.match(card, /station-tile-expand/);
  assert.match(card, /station-tile-expand-label/);
  assert.match(card, /t\("详情", "Details"\)/);
  assert.match(card, /id=\{expanderID\}/);
  assert.match(card, /aria-expanded=\{expanded\}/);
  assert.match(card, /aria-controls=\{detailsID\}/);
  assert.match(card, /station-tile-phase/);
  assert.match(card, /station-tile-pill is-desired/);
  assert.match(card, /station-tile-pill is-actual/);
  assert.match(card, /station-tile-action/);
  assert.match(card, /variant === "control"/);
  assert.match(card, /station-control-row/);
  // An alert robot (power fault, e-stop, failed self-check, maintenance) rings its tile.
  assert.match(card, /needsAttention\(tile, labels\) && "is-alert"/);
  assert.match(card, /"station-tile",\s*expanded && "is-expanded"/);
  // Details are no longer rendered inside the card.
  assert.doesNotMatch(card, /stations-card-details|stations-card-tabs|role="tablist"/);
  assert.doesNotMatch(card, /<NodeCameras/);
});

test("power and driver actions are always on the tile, grouped by function", () => {
  // Both halves of each pair are fixed on the card; the current state only disables what it cannot act on.
  assert.match(card, /actionGroups/);
  assert.match(robotPowerLib, /action: "power_on"/);
  assert.match(robotPowerLib, /action: "power_off"/);
  assert.match(robotPowerLib, /action: "driver_on"/);
  assert.match(robotPowerLib, /action: "driver_off"/);
  assert.match(card, /label: \["电源", "Power"\]/);
  assert.match(card, /label: \["驱动", "Driver"\]/);
  assert.match(card, /station-tile-action-group/);
  assert.match(card, /RobotPoseButton/);
  // A disabled action explains the state that blocks it; the note line says it visibly.
  assert.match(card, /robotPowerActionBlocked\(action, powerNow, zh\)/);
  assert.match(card, /onPress=\{power\.press\}/);
  assert.match(card, /onPress\(action, label\)/);
  assert.match(card, /robotPowerStateNote\(tile\.power, zh\)/);
  assert.match(card, /station-tile-action-note/);
  assert.match(cardsStyles, /station-tile-action-group/);
  assert.match(cardsStyles, /station-tile-action-note/);
  // The dock is a surface of the page palette under the picture, never the picture's dark glass.
  assert.match(cardsStyles, /\.stations-page \.station-tile-dock \{/);
  assert.match(cardsStyles, /\.stations-page \.station-tile-dock-status \{/);
  assert.match(cardsStyles, /\.stations-page \.station-tile-pill \{/);
  assert.doesNotMatch(cardsStyles, /station-tile-overlay\.is-bottom/);
  // A wide dock sets the state beside the controls instead of stacking them.
  assert.match(cardsStyles, /@container station-dock \(min-width: 600px\)/);
})

test("a power request reports sending, acceptance and the robot's own observation on its card", () => {
  assert.match(card, /station-tile-request/);
  assert.match(card, /powerRequestText/);
  assert.match(card, /已受理/);
  assert.match(card, /已生效/);
  assert.match(card, /未观测到/);
  assert.match(card, /robotPowerActionTiming/);
  assert.match(cardsStyles, /station-tile-request/);
  // Per-robot request state in the hook, followed on the Node source the page already uses, not a refresh loop.
  assert.match(power, /export interface RobotPowerRequest/);
  assert.match(trackedRequests, /const \[requests, setRequests\]/);
  assert.match(power, /const OBSERVE_INTERVAL_MS = 500;/);
  assert.match(power, /await confirmInPage\(/);
  assert.match(power, /ACTION_WINDOW_MS/);
  assert.match(power, /if \(watchRef\.current && succeeded\.length\) \{\s*observePower\(\{ tracked, watch: watchRef\.current,/);
  assert.match(power, /phase: "unconfirmed"/);
  assert.match(power, /phase: "observed"/);
  assert.match(page, /nodesApi\.get\(target\.node, \{ namespace: target\.namespace \}\)/);
  assert.match(page, /observe: observeRobotPower/);
  assert.match(page, /rlark\.io\/power/);
  // The page-level toast still reports the Gateway's answer.
  assert.match(page, /stations-power-toast/);
  assert.match(page, /power\.activeLabel/);
  assert.match(page, /state=\{power\}/);
  assert.match(page, /state\.failed/);
  assert.match(page, /state\.clear/);
  assert.match(page, /showMessage=\{false\}/);
  assert.match(trackedRequests, /const \[activeLabel/);
  assert.match(trackedRequests, /const \[failed/);
  assert.match(trackedRequests, /const clear =/);
  assert.match(power, /failures\.length > 0/);
  assert.match(controls, /showMessage/);
  assert.match(cardsStyles, /stations-power-toast/);
  assert.match(cardsStyles, /stations-power-spinner/);
});

test("a faulted power state and the Node's power note are visible", async () => {
  assert.match(robotPowerLib, /fault:\s*\{ label:\s*\["硬件报错"/);
  const { actualPowerPill } = await import("../dist/test/astribot/lib/stationTile.js");
  assert.deepEqual(actualPowerPill({ power: "fault", offline: false }, true), { tone: "alert", text: "硬件报错" });
  assert.deepEqual(actualPowerPill({ power: "", offline: false }, true), { tone: "none", text: "未上报" });
  assert.deepEqual(actualPowerPill({ power: "ready", offline: true }, true), { tone: "offline", text: "离线" });
  assert.match(card, /actualPowerPill\(tile, zh\)/);
  assert.match(controls, /回位不可用/);
  assert.match(panel, /powerNote/);
  assert.match(page, /rlark\.io\/power/);
});

test("home is one press and its stop is always at hand", () => {
  for (const source of [controls, robotPose, card, panel, page]) assert.doesNotMatch(source, /onPointerDown|setInterval\(tick|releasePoseSessions|按住回位/);
  // The page's stop is outside the filters, the views and the choice, and moves into an open dialog.
  assert.match(page, /heldRobots\.length > 0 && <StopAll robots=\{heldRobots\} host=\{stopHost\}/);
  assert.match(page, /function StopAll\([\s\S]*?return host \? createPortal\(stopAll, host\) : stopAll;/);
  assert.match(page, /const stopHost = confirmHost \?\? toastHost/);
  assert.match(page, /isRobotNode\(robot\.labels\) && !retired\.has\(robot\.key\)/);
  // The host of an open dialog takes no clicks itself.
  assert.match(selectionStyles, /\.stations-stop-all \{[^}]*pointer-events: auto/);
  assert.match(card, /<RobotStopButton robots=\{\[poseRobot\]\}/);
  assert.match(panel, /<RobotStopButton robots=\{\[poseRobot\]\}/);
  assert.match(card, /<RobotPoseStatus robot=\{poseRobot\}/);
  // A power request under way keeps no other one from being sent.
  for (const source of [controls, panel, table]) assert.doesNotMatch(source, /power\.pending/);
  assert.match(page, /zh=\{zh\}\s+restartBusy=/);
});

test("the detail panel uses the full row for identity, network and conditions", () => {
  assert.match(panel, /station-detail-panel/);
  assert.match(panel, /station-detail-columns/);
  assert.match(panel, /station-detail-conflict/);
  assert.match(panel, /conflictUID/);
  assert.match(panel, /conditionView/);
  assert.match(panel, /station-condition-list/);
  assert.match(panel, /station-condition-pill/);
  assert.match(panel, /<NodeLinks/);
  assert.match(panel, /<NodeCameras/);
  assert.match(panel, /CopyValue/);
  assert.match(panel, /stationDeleteReason/);
  assert.match(panel, /aria-describedby/);
  // The native dialog closes on Escape; the panel no longer duplicates an onKeyDown Escape handler.
  assert.match(dialogShell, /addEventListener\("close"/);
  // The title is focused by the dialog after showModal; the panel must not try earlier, when nothing inside
  // the not-yet-open dialog can hold focus (that left focus on the section itself).
  assert.match(panel, /data-detail-title tabIndex=\{-1\}/);
  assert.doesNotMatch(panel, /titleRef|useEffect\(\(\) => \{\s*\/\/ Keep the keyboard focus/);
  assert.match(dialogShell, /showModal\(\)/);
  assert.match(dialogShell, /if \(covered\) event\.preventDefault\(\);[\s\S]*?onCancel=\{cancel\}/);
  assert.match(page, /<StationDetail\s[\s\S]*?covered=\{Boolean\(zoom\)\}/);
  assert.match(operator, /<StationDetailDialog [^>]*covered=\{Boolean\(zoom\)\}/);
  assert.match(dialogShell, /querySelector<HTMLElement>\("\[data-detail-title\]"\)\?\.focus\(\{ preventScroll: true \}\)/);
  // The identity-verification note is a muted line unless it is a mismatch, which stays an alert like it is on
  // the tile and the inventory row.
  assert.match(panel, /<small className=\{siteNode\.identity_verified === "False" \? "is-alert" : undefined\}>/);
  assert.match(cardsStyles, /station-detail-field dd strong small\.is-alert/);
  // Opening a detail must not scroll the page away from the tile the user clicked.
  assert.doesNotMatch(panel, /scrollIntoView/);
  assert.doesNotMatch(dialogShell, /scrollIntoView/);
  for (const label of ["重发入网码", "作废入网码", "删除记录"]) {
    assert.ok(panel.includes(label), `the detail offers ${label}`);
  }
  assert.match(fields, /export function NetworkBadge/);
  assert.match(fields, /export function CopyValue/);
});

test("station details use equal-width columns and stack on narrow dialogs", () => {
  assert.match(cardsStyles, /\.station-detail-columns\s*\{\s*grid-template-columns: repeat\(3, minmax\(0, 1fr\)\)/);
  assert.match(cardsStyles, /@container \(width < 960px\)\s*\{[^@]*\.stations-page \.station-detail-columns\s*\{ grid-template-columns: repeat\(2, minmax\(0, 1fr\)\)/);
  assert.match(cardsStyles, /@container \(width < 640px\)\s*\{[^@]*\.stations-page \.station-detail-columns[^{]*\{ grid-template-columns: minmax\(0, 1fr\)/);
});

test("Hub links show a collapsed summary below the station detail columns", () => {
  assert.match(panel, /<StationMetadataColumns[\s\S]*?\/>\s*\{siteNode && \(?\s*<NodeLinks[\s\S]*?collapsible\s*\/>/);
  assert.match(nodeLinks, /<details className="station-network-links">\s*<summary>[\s\S]+nodeLinkLine\(site, zh\)/);
});

test("the camera dialog streams at the page's rate and returns focus to its button", () => {
  assert.match(dialog, /showModal\(\)/);
  assert.match(dialog, /addEventListener\("close"/);
  assert.match(dialog, /cameraStreamPath\(node, namespace, view, fps, nodeUID\)/);
  assert.match(dialog, /return pollWhileVisible\(connect, \{/);
  assert.match(dialog, /closing\.abort\(\)/);
  assert.match(card, /nextDelayMs = \(\) => nextSnapshotDelayMs\(\)/);
  assert.match(card, /return pollSerially\(async \(signal\) => \{/);
  assert.match(card, /return nextDelayMs\(performance\.now\(\) - started\);\s*\}, firstDelayMs\)/);
  assert.match(card, /readCameraAge\(response\.headers\.get\("X-Age-Seconds"\)\)/);
  assert.match(dialog, /onDismiss/);
  assert.match(dialog, /aria-labelledby="station-camera-dialog-title"/);
  assert.match(page, /const closeZoom =/);
  assert.match(page, /trigger\?\.focus\(\)/);
});

test("the robot grid fills its row and inventory nodes render as quiet rows", () => {
  // Three tracks that fill the row, stepping down on narrower screens.
  assert.match(cardsStyles, /\.stations-page \.stations-card-grid\.is-robot-grid/);
  assert.match(cardsStyles, /repeat\(3, minmax\(0, 1fr\)\)/);
  assert.match(cardsStyles, /repeat\(2, minmax\(0, 1fr\)\)/);
  // The wall has no panel chrome around it.
  assert.match(cardsStyles, /\.stations-group\.stations-robot-group/);
  assert.match(cardsStyles, /background: transparent/);
  // Inventory rows: icon, name, dot status, mono facts, chevron; hover tone; hairline separators.
  assert.match(page, /className="stations-inv-list"/);
  assert.match(page, /station-inv-row/);
  assert.match(page, /station-inv-status/);
  assert.match(page, /station-inv-facts/);
  assert.match(page, /station-inv-expand/);
  assert.match(cardsStyles, /\.station-inv-row/);
  assert.match(cardsStyles, /\.station-inv-expand/);
  // The robot cluster head reports driver readiness and camera trouble at a glance.
  assert.match(page, /驱动就绪/);
  assert.match(page, /相机异常/);
});

test("the card shows the robot's round trip, flagged past 10 ms", () => {
  // The clock measurement's round trip, after the UID; a queued link reads at once on the card.
  assert.match(card, /UID \{shortUID\(station\.spec\.nodeUID\)\}<\/code>\s*\{siteNode\?\.clock && [\s\S]*?round_trip_ms > 10 \? " is-slow"/);
  assert.match(card, /\{t\("往返", "RTT"\)\}(?:\s|\{" "\})*\{siteNode\.clock\.round_trip_ms < 10/);
  assert.match(cardsStyles, /\.station-tile-rtt\.is-slow \{ color:/);
});

test("the card top line carries the main camera name, frame age and fetch time", () => {
  // The main camera's name, frame age and fetch time sit with the robot's name, above the model / UID line.
  assert.match(card, /className="station-tile-title"[\s\S]*?<small\s+ref=\{camera\.metrics\}\s+className="station-tile-camera-metrics"/);
  assert.match(card, /station-tile-title[\s\S]*?UID \{shortUID\(station\.spec\.nodeUID\)\}/);
  assert.match(card, /`\$\{bigName\} · \$\{t\("帧龄", "Frame age"\)\} \$\{formatCameraMilliseconds\(age\)\}`/);
  assert.match(card, /`\$\{t\("取图", "Fetch"\)\} \$\{formatCameraMilliseconds\(shot\.fetchMs\)\}`/);
  assert.match(cardsStyles, /\.stations-page \.station-tile-top \{ display: flex; flex-wrap: wrap/);
  assert.match(cardsStyles, /@container stations-frame \(max-width: 720px\)/);
});

test("one rate and one live-stream maximum are set on the page, not on a picture", () => {
  assert.match(shared, /CAMERA_FPS_OPTIONS\.map/);
  assert.match(shared, /LIVE_STREAM_CHOICES\.map/);
  assert.match(page, /usePersistentState<CameraFps>/);
  assert.match(page, /usePersistentState<LiveStreamChoice>/);
  assert.match(page, /cameraMediaScheduler\.setMaxLiveStreams\(liveLimit\)/);
  for (const picture of [card, dialog]) assert.doesNotMatch(picture, /<select/);
  assert.match(page, /<CameraPreviewDialog[\s\S]*?fps=\{fps\}/);
  assert.match(page, /<CameraWallView[\s\S]*?fps=\{fps\}/);
  assert.match(page, /liveEnabled: viewState\.cardLive, fps: viewState\.fps \}/);
});

test("changing the rate restarts the card's single stream at the new fps", () => {
  // The main camera streams through the existing camera stream path, so the rate is a real request parameter.
  assert.match(card, /cameraStreamPath\(node, namespace, streamView, fps, nodeUID\)/);
  assert.match(card, /URL\.createObjectURL\(new Blob\(\[jpeg\], \{ type: "image\/jpeg" \}\)\)/);
  // Fetch time is measured to the first complete JPEG.
  assert.match(card, /fetchMs \?\?= receivedAt - started/);
  // Only one subscription exists: the render for a new rate aborts the old one first.
  assert.match(card, /\[streaming, node, namespace, streamView, fps, zh, nodeUID, load, keepShot\]/);
  assert.match(card, /return \(\) => \{\s*closing\.abort\(\);\s*clearTimeout\(timer\);/);
  assert.match(card, /stopPolling\(\);\s*stopPolling = undefined;\s*onStop\(\);/);
});

test("high-frequency camera numbers never re-render React", () => {
  // Frame age and fetch time are written to the DOM node on an animation-frame throttle.
  assert.match(card, /target\.current\.textContent = shown \? describe\(shown\) : ""/);
  assert.match(card, /liveCaption\(metrics, \(shot\) => formatLiveMetrics\(shot, /);
  assert.match(card, /window\.requestAnimationFrame\(\(\) => \{\s*painting = 0;\s*paint\(\);\s*\}\)/);
  // One timer paints the frame-age line and closes the measured-rate window; no React state changes.
  assert.match(card, /window\.setInterval\(\(\) => \{\s*if \(document\.hidden\) return;\s*caption\.paint\(\);\s*const measured = rate\.take\(\);/);
  assert.doesNotMatch(card, /setNow/);
  // A frame kept longer than ten seconds reads stale even if the camera reported a smaller age.
  assert.match(card, /at - shot\.receivedAt >= 10000 \|\| \(age !== undefined && age >= 5000\)/);
  assert.match(card, /schedulePaint\(\);/);
});

test("a card shows the rate the browser actually received, or that it is snapshots and why", () => {
  // Distinct frames are counted after the identical-frame check, in windows of about one second from the first frame.
  assert.match(card, /if \(since\) frames\+\+;\s*else since = at;/);
  assert.match(card, /const rate = \(frames \* 1000\) \/ \(now - since\)/);
  assert.match(card, /<small ref=\{camera\.measuredFps\} className="station-tile-measured-fps"[\s\S]*?className="station-tile-phase"/);
  assert.match(cardsStyles, /\.stations-page \.station-tile-measured-fps/);
  assert.match(card, /`\$\{t\("实测", "Measured"\)\} \$\{rate\.toFixed\(1\)\} FPS`/);
  assert.match(card, /function noFramesLabel\([\s\S]*?text: t\("抽帧", "Snapshots"\)/);
  assert.match(card, /if \(!snapshots\) return \{ text: "", title: "" \};\s*return \{\s*text: t\("抽帧", "Snapshots"\)/);
  assert.match(card, /if \(!streaming\) writeRateLabel\(measuredFps\.current, \{ text: stillsText, title: stillsTitle \}\)/);
  assert.match(card, /onStopped: \(refusal\) => \{\s*still\.abort\(\);\s*onDisconnected\(refusal\);/);
  assert.match(card, /refusal = reason;\s*onDisconnected\(refusal\)/);
  assert.match(card, /onDisconnected: \(refusal\) => \{\s*rate\.reset\(\);\s*writeRateLabel\(measuredFps\.current, noFramesLabel\(refusal, zh\)\)/);
  // The dialog keeps its own measured rate, apart from the card's.
  assert.match(dialog, /station-preview-actual-fps/);
});

test("the card stream pauses in a hidden tab, falls back to a still and cleans up completely", () => {
  assert.match(card, /if \(document\.hidden\) stop\(\);\s*else stopPolling \?\?= pollSerially\(read\);/);
  assert.match(card, /document\.addEventListener\("visibilitychange", visibility\)/);
  assert.match(card, /document\.removeEventListener\("visibilitychange", visibility\)/);
  assert.match(card, /onHidden: caption\.clear,/);
  assert.match(card, /clear\(\) \{\s*shown = undefined;\s*paint\(\);/);
  assert.match(card, /onStopped\(refusal\);\s*if \(document\.hidden\) onHidden\(\);/);
  // A gateway without a stream still shows its still-frame endpoint on the card.
  assert.match(card, /cameraFramePath\(node, namespace, streamView, nodeUID\)/);
  // Unmount and rate changes release timers, subscriptions, animation frames and object URLs.
  assert.match(card, /window\.clearInterval\(tick\)/);
  assert.match(card, /window\.cancelAnimationFrame\(painting\)/);
  // The last picture stays (lastShots): its object URL is released when the next one replaces it.
  assert.match(card, /if \(url\) keepShot\(streamView, lastShot\(url, last\)\)/);
  assert.match(card, /if \(previous\) window\.setTimeout\(\(\) => URL\.revokeObjectURL\(previous\.url\), 1000\)/);
  assert.doesNotMatch(card, /setFrames\(\{\}\)/);
  assert.match(card, /if \(previousUrl\) URL\.revokeObjectURL\(previousUrl\)/);
  assert.match(card, /image\?\.removeAttribute\("src"\)/);
  assert.match(card, /if \(!streaming \|\| !streamView\)/);
});

test("the tile keeps its reserved hint slot and mono facts row", () => {
  assert.match(card, /station-tile-facts/);
  assert.match(cardsStyles, /\.station-tile-facts/);
  assert.match(cardsStyles, /font-variant-numeric: tabular-nums/);
});

test("robot telemetry starts visible and metadata shares one closed disclosure", async () => {
  const body = await readFile(new URL("../src/astribot/pages/StationBodyStatePanel.tsx", import.meta.url), "utf8");
  const models = await readFile(new URL("../src/astribot/pages/RobotModels.tsx", import.meta.url), "utf8");
  assert.match(panel, /className="station-detail-robot"[\s\S]*?<NodeCameras[\s\S]*?<StationBodyStatePanel/);
  assert.match(panel, /<StationBodyStatePanel[\s\S]*?\/>\s*\)\}\s*<StationMetadata\s/);
  assert.match(panel, /function StationMetadata\([\s\S]*?return \(\s*<details className="station-detail-metadata">[\s\S]*?<StationMetadataColumns[\s\S]*?<NodeLinks[\s\S]*?<\/details>/);
  assert.match(body, /<section className="station-body"/);
  assert.doesNotMatch(body, /<details|onToggle/);
  assert.match(body, /<table\s+className=\{`station-body-table \$\{className\}`\}/);
  assert.match(body, /<BodyTable[^<]*className="station-body-poses"[\s\S]*?<BodyTable[^<]*className="station-body-joints"/);
  assert.match(body, /<PoseValues\s+axes=\{positionAxes\}[\s\S]*?<PoseValues\s+axes=\{orientationAxes\}/);
  assert.match(models, /<article className="robot-model-card"[\s\S]*?<header className="robot-model-header">[\s\S]*?<div className="robot-model-capabilities">[\s\S]*?<\/article>/);
});

test("an offline robot offers a bounded re-check and says where the browser stops", () => {
  // The card's recovery line carries the last report and tunnel state (both already on the tile) and the boundary of
  // what re-check can reach; the button runs the page's own load, not a second reader.
  assert.match(stationDisplay, /export function stationRecoveryHint/);
  assert.match(stationDisplay, /现场或走带外接入/);
  assert.match(stationDisplay, /out-of-band path/);
  assert.match(card, /stationRecoveryHint\(station, now, zh\)/);
  assert.match(card, /station-tile-recovery/);
  assert.match(card, /station-tile-recovery-note/);
  assert.match(card, /station-tile-recheck/);
  assert.match(card, /recheck\.pending/);
  assert.match(card, /recheck\.run/);
  assert.match(page, /const \[recheckKey, setRecheckKey\] = useState\(""\)/);
  assert.match(page, /const recheck = async \(item: StationItem\)/);
  assert.match(page, /await load\(\);\s*\} finally \{\s*setRecheckKey\(""\);/);
  assert.match(page, /recheck: \{\s*pending: actions\.recheckKey === key,\s*run: \(\) => void actions\.recheck\(item\),\s*\}/);
  // The open detail repeats the note and offers the same re-read.
  assert.match(panel, /stationRecoveryHint\(station, now, zh\)/);
  assert.match(panel, /station-detail-recovery/);
  assert.match(panel, /重新检测/);
  assert.match(cardsStyles, /\.station-tile-recovery/);
  assert.match(cardsStyles, /\.station-tile-recheck/);
  assert.match(cardsStyles, /\.station-detail-recovery/);
});

test("an offline robot offers Rejoin beside Re-check, and Rejoin explains instead of navigating", () => {
  // The second entry is not a second re-check and it never navigates; it assesses the robot path on the card.
  assert.match(card, /station-tile-recovery-actions/);
  assert.match(card, /className="station-tile-recheck station-tile-rejoin"/);
  assert.match(card, /重新接入/);
  assert.match(card, /Rejoin/);
  assert.match(card, /onClick=\{rejoin\.press\}/);
  assert.match(card, /disabled=\{recheck\.pending \|\| rejoin\.pending\}/);
  assert.match(cardsStyles, /\.station-tile-recovery-actions/);
  // A robot's manual entry is Add node's machine workspace with its cluster, never the Server SSH form.
  assert.match(page, /const manualRobotRejoin = \(item: StationItem\) =>/);
  assert.match(page, /clusterForStation\(clusters, item\.metadata\.namespace\)/);
  assert.match(page, /method: "machines"/);
  assert.match(page, /manual:\s*\(\) => actions\.manualRobotRejoin\(item\)/);
  // Explaining a robot still does not open SSH or delete a record. Submitting a joined robot uses the rejoin API.
  assert.match(rejoinHook, /const submitRobotRejoin[\s\S]*?await submitRejoin\(/);
  assert.doesNotMatch(rejoinHook + rejoinRequest, /nodeJoinsApi|nodeAdmissionsApi|removeNode|clearNodeRecord|deleteStation/);
  assert.match(rejoinRequest, /machinesApi\.rejoin/);
});

test("an online S1U robot offers a confirmed whole-machine restart through the one-shot Node label", () => {
  // The entry exists only for a Bound S1U robot: the tuner that acts on the label is the robot Addon's.
  assert.match(page, /machineModel\(labels\)\.toLowerCase\(\) === "s1u"/);
  assert.match(page, /stationPhase\(item\) === "Bound"/);
  assert.match(page, /const restartPress = async \(item: StationItem\)/);
  // The confirmation says someone must be on site and that a Run is interrupted, not waited for.
  assert.match(page, /confirmInPage\(message,/);
  assert.match(page, /现场有人/);
  assert.match(page, /someone is on site/);
  assert.match(page, /Run 会立即被打断/);
  assert.match(page, /A Run that is using the robot is interrupted at once/);
  assert.match(page, /nodeUID: item\.spec\.nodeUID/);
  // Public administration uses the versioned Gateway POST. Internal administration keeps its older Node PATCH call.
  assert.match(stationsApi, /requestRestart\(node: string, namespace: string, requestID: string, resourceVersion: string, nodeUID: string\)/);
  assert.match(stationsApi, /if \(webBase\(\) === "\/rlark"\)[\s\S]*?method: "POST", body: \{ request_id: requestID, node_uid: nodeUID, resource_version: resourceVersion \}/);
  assert.match(stationsApi, /labels: \{ \[RESTART_REQUEST_LABEL\]: requestID \},\s*resourceVersion,/);
  assert.match(stationsApi, /nodesApi\.patch/);
  assert.doesNotMatch(page, /robot-restart/);
  assert.doesNotMatch(page, /wake-on-lan|WakeOnLan/i);
  // A read that passed the outstanding check pins the write: 409 asks for a re-check and is never retried.
  assert.match(restartHook, /resourceVersion = node\.metadata\.resourceVersion/);
  assert.match(restartHook, /requestRestart\(\s*target\.node,\s*target\.namespace,\s*requestID,\s*resourceVersion,\s*target\.nodeUID,?\s*\)/);
  assert.match(restartHook, /ApiError/);
  assert.match(restartHook, /status === 409/);
  assert.match(restartHook, /不会自动重试写入|not retried automatically/);
  // The same UID binding guards the preflight read and every observation.
  assert.match(restartHook, /restartUIDMatches\(target\.nodeUID, node\.status\?\.kubernetesNodeUID\)/);
  assert.match(restartHook, /!restartUIDMatches\(target\.nodeUID, observedUID\)/);
  // An older, untracked request on the Node is visible and blocks a second submission.
  assert.match(restartLib, /export function outstandingRestart/);
  assert.match(page, /outstandingRestart\(observation\)/);
  assert.match(page, /blocked:\s*outstanding &&/);
  assert.match(page, /restart\.requests\[key\]/);
  // The card shows the state and the control group; the request is followed on the Node by name on a bounded series.
  assert.match(card, /station-tile-restart/);
  assert.match(card, /station-tile-action-group is-restart/);
  assert.match(card, /整机重启|Restart/);
  assert.match(card, /is-restart/);
  assert.match(restartHook, /RESTART_OBSERVE_INTERVAL_MS = 1000/);
  assert.match(restartHook, /RESTART_WINDOW_MS = 8 \* 60 \* 1000/);
  assert.match(restartHook, /nodesApi\.get\(target\.node, \{ namespace: target\.namespace \}\)/);
  assert.match(restartLib, /rlark\.io\/restart-request-state/);
  assert.match(restartLib, /rlark\.io\/restart-request/);
  assert.match(cardsStyles, /\.station-tile-restart/);
  assert.match(cardsStyles, /station-tile-action-group\.is-restart/);
  // The page-level toast reports the Gateway's answer, like the power one.
  assert.match(page, /restart\.activeLabel/);
  assert.match(page, /state=\{restart\}/);
});

test("restart records tell submitted, waiting, restarting, done and failed apart", async () => {
  const { readNodeRestart, restartPhaseOf, outstandingRestart, restartUIDMatches, restartWhy } = await import("../dist/test/astribot/lib/nodeRestart.js");
  const { newRequestID } = await import("../dist/test/astribot/lib/requestID.js");
  const label = { "rlark.io/restart-request": "ui-abc" };
  // Written, not picked up yet: outstanding, and a second request must not overwrite it.
  let observation = readNodeRestart(label, {});
  assert.equal(restartPhaseOf(observation, "ui-abc"), "");
  assert.deepEqual(outstandingRestart(observation), { request: "ui-abc", phase: "submitted", why: "" });
  // The tuner's guard: it has the request but a reason holds it.
  observation = readNodeRestart(label, { "rlark.io/maintenance": JSON.stringify({ of: "request ui-abc", state: "waiting", why: "Run run-1 holds the robot" }) });
  assert.equal(restartPhaseOf(observation, "ui-abc"), "waiting");
  assert.match(outstandingRestart(observation).why, /Run run-1/);
  // Started: the record names the request while the host is still coming back.
  observation = readNodeRestart(label, { "rlark.io/restart-request-state": JSON.stringify({ kind: "host", profile: "ui-abc", attempts: 1, was: "6.8.0" }) });
  assert.equal(restartPhaseOf(observation, "ui-abc"), "acting");
  // Done: the boot that followed is recorded, and the label is then history so a new id may be asked for.
  observation = readNodeRestart(label, { "rlark.io/restart-request-state": JSON.stringify({ kind: "host", profile: "ui-abc", done: "2026-11-27T10:00:00Z" }) });
  assert.equal(restartPhaseOf(observation, "ui-abc"), "done");
  assert.equal(outstandingRestart(observation), undefined);
  // Failure the tuner reports against the request.
  observation = readNodeRestart(label, { "rlark.io/restart-request-state": JSON.stringify({ profile: "ui-abc", failed: "the robot did not come down" }) });
  assert.equal(restartPhaseOf(observation, "ui-abc"), "failed");
  assert.match(restartWhy(observation, "ui-abc"), /did not come down/);
  assert.equal(outstandingRestart(observation), undefined, "a failed value is not outstanding");
  // Without a final record the tuner may still carry it out: outstanding, whatever its maintenance says.
  observation = readNodeRestart(label, { "rlark.io/maintenance": JSON.stringify({ of: "request ui-abc", state: "failed", why: "again in an hour" }) });
  assert.equal(outstandingRestart(observation).request, "ui-abc");
  // Records of another request do not answer for this one.
  assert.equal(restartPhaseOf(readNodeRestart({ "rlark.io/restart-request": "ui-abc" }, { "rlark.io/restart-request-state": JSON.stringify({ profile: "other", done: "2026-11-27T10:00:00Z" }) }), "ui-abc"), "");
  // A fresh id every time, valid as a Kubernetes label value.
  const id = newRequestID("ui", 1_700_000_000_000, () => 0.5);
  assert.match(id, /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/);
  assert.ok(id.length <= 63);
  assert.notEqual(newRequestID("ui", 1_700_000_000_000, () => 0.25), newRequestID("ui", 1_700_000_000_000, () => 0.75));
  // Identity: a missing or different UID is never the bound machine.
  assert.equal(restartUIDMatches("uid-a", "uid-a"), true);
  assert.equal(restartUIDMatches("uid-a", "uid-b"), false);
  assert.equal(restartUIDMatches("", "uid-a"), false);
});

test("another restart waits for the one asked for here to end", async () => {
  const { restartBlockedReason, restartUnfinished } = await import("../dist/test/astribot/lib/nodeRestart.js");
  const asked = (phase) => ({ request: { requestID: "ui-abc", phase } });
  for (const phase of ["sending", "submitted", "waiting", "acting", "unconfirmed"]) {
    assert.equal(restartUnfinished(asked(phase)), true);
    assert.match(restartBlockedReason(asked(phase), false), /has not finished/);
  }
  for (const restart of [{}, asked("done"), asked("failed")]) assert.equal(restartBlockedReason(restart, false), "");
  assert.equal(restartBlockedReason({ blocked: "offline", ...asked("acting") }, false), "offline");
});

test("fleet views share KPI filters and select across all loaded pages", () => {
  assert.match(page, /stationsApi\s*\.summary\(clusterID/);
  assert.match(page, /computeFleetSummary\(fleet, /);
  assert.match(page, /setSummaryFilter/);
  assert.match(page, /defaultViewModeForCount/);
  assert.match(page, /localStorage\.setItem\(VIEW_STORAGE_KEY, mode\)/);
  assert.match(page, /visibleRobots\.map\(selectionKey\)/);
  assert.match(page, /while \(next\)/);
  assert.match(page, /admissionsScope:\s*overlayState\.showAdmissions \? "\*" : detailClusterID/);
});

test("only virtual rows mount and live connections use shared view budgets and dialog priority", async () => {
  const table = await readFile(new URL("../src/astribot/pages/StationsTableView.tsx", import.meta.url), "utf8");
  const wall = (await Promise.all([
    readFile(new URL("../src/astribot/pages/CameraWallView.tsx", import.meta.url), "utf8"),
    readFile(new URL("../src/astribot/lib/cameraWallLayout.ts", import.meta.url), "utf8"),
  ])).join("\n");
  assert.match(table, /computeVirtualWindow\([\s\S]*?overscan: 8/);
  assert.match(table, /items\.slice\(startIndex, endIndex\)/);
  assert.doesNotMatch(table, /cameraStreamPath|useCameraClock/);
  assert.match(card, /memo\(\s*function StationCard/);
  assert.match(card, /cameraMediaScheduler\.acquire\(leaseID/);
  assert.match(card, /cameraMediaScheduler\.promote\(leaseID, "pinned"\)/);
  assert.match(card, /const wantsLive = mediaActive && previewActive/);
  assert.match(card, /mjpegWanted: wantsLive/);
  assert.match(card, /useCameraClock\(node, namespace, streaming,/);
  assert.match(wall, /WALL_PAGE_SIZE = WALL_COLUMNS \* WALL_ROWS/);
  assert.match(wall, /setMaxLiveStreams\(WALL_PAGE_SIZE\)/);
  assert.match(page, /if \(view !== "wall"\) cameraMediaScheduler\.setMaxLiveStreams\(liveLimit\)/);
  assert.match(dialog, /priority: "dialog"/);
  assert.match(dialog, /cameraMediaScheduler\.acquire\(leaseID, priority, setLiveGranted\)/);
});

test("the camera wall centers a real 16:9 frame instead of letterboxing a full-width cell", async () => {
  const wall = (await Promise.all([
    readFile(new URL("../src/astribot/pages/CameraWallView.tsx", import.meta.url), "utf8"),
    readFile(new URL("../src/astribot/lib/cameraWallLayout.ts", import.meta.url), "utf8"),
  ])).join("\n");
  assert.match(wall, /function wallFrameSize/);
  assert.match(wall, /const widthFit = \(contentWidth - padX - \(columns - 1\) \* gap\) \/ columns/);
  assert.match(wall, /const heightFit\s*=\s*\(contentHeight - \(rows - 1\) \* gap\) \/ rows - statusH/);
  assert.match(wall, /Math\.min\(widthFit,\s*(?:Math\.max\(1, heightFit\)\s*\*\s*16|\(Math\.max\(1, heightFit\)\s*\*\s*16\))\s*\/\s*9\s*,?\)/);
  assert.match(wall, /gridW: WALL_COLUMNS \* videoW \+ \(WALL_COLUMNS - 1\) \* gap/);
  assert.match(cardsStyles, /\.stations-page \.stations-wall-tile \.station-tile-main \{[\s\S]*?aspect-ratio: 16 \/ 9;/);
  assert.match(cardsStyles, /\.stations-wall-grid \{[\s\S]*?margin-inline: auto;/);
  assert.match(cardsStyles, /\.stations-page \.stations-wall-tile \.station-camera-frame img \{[\s\S]*?object-fit: contain;/);
  assert.match(cardsStyles, /\.stations-page \.stations-wall-tile \.station-camera\.is-missing \.station-camera-frame/);
  assert.match(cardsStyles, /\.stations-page \.stations-wall-tile \.station-camera\.is-empty \.station-camera-frame/);
  assert.doesNotMatch(cardsStyles, /\.stations-wall-grid \{[^}]*[^-]width:\s*100%/);
});

test("the batch drawer shows failed robots and forwards retry and dismiss", async () => {
  const batchPanel = await readFile(new URL("../src/astribot/components/BatchProgressPanel.tsx", import.meta.url), "utf8");
  assert.match(page, /refreshAll: refreshRobotPowerNodes/);
  assert.match(page, /<BatchProgressPanel[\s\S]*?batch=\{power\.batch\}/);
  assert.match(batchPanel, /item\.status === "failed"/);
  assert.match(batchPanel, /item\.error/);
  assert.doesNotMatch(batchPanel, /cancel|queued/i);
  assert.match(batchPanel, /void retryFailed\(\)/);
  assert.match(batchPanel, /onClick=\{dismissBatch\}/);
});

test("the offline recovery line explains the robot boundary and keeps an explicit manual entry", () => {
  // The page assesses from data it already holds and never starts a Server SSH NodeJoin for a robot.
  assert.match(rejoinHook, /assessRobotRejoin\(\{/);
  assert.match(rejoinHook, /setRejoinNotice\(\(current\) => \(\{ \.\.\.current, \[key\]: `\$\{stationRecoveryHint\(item, now, zh\)\} \$\{message\}` \}\)\)/);
  assert.match(rejoinHook, /if \(assessment\.kind !== "joined-offline"\) \{\s*explain\(assessment\.message\);\s*return;/);
  assert.match(page, /onJoin\(undefined, \{ \.\.\.\(cluster \? \{ clusterID: cluster\.id \} : \{\}\), method: "machines" \}\)/);
  assert.doesNotMatch(page, /nodeJoinsApi/);
  assert.doesNotMatch(rejoinHook, /nodeJoinsApi/);
  // The card reports the assessment and only then offers the manual entry; the primary button never navigates.
  assert.match(card, /rejoin: StationRejoinControl/);
  assert.match(card, /aria-live="polite"/);
  assert.match(card, /\(rejoin\.notice \|\| rejoin\.task\?\.alert\) && \(?\s*<button[\s\S]*?station-tile-rejoin-manual/);
  assert.match(cardsStyles, /station-tile-recovery\.is-unavailable/);
  assert.match(cardsStyles, /station-tile-rejoin-status/);
  // A joined offline robot may submit; stopped joins still name the Machine path, and SSH stays Server-only.
  assert.match(rejoinLib, /POST \/api\/v1\/station\/machines/);
  assert.match(rejoinLib, /Machine 与 NodeClass 入网/);
  assert.match(rejoinLib, /SSH 入网只支持 Server/);
});

test("robots keep their places whoever holds them, in a fixed order, and are wanted home together", () => {
  assert.match(page, /useState<StationFilterValues>\(\{[\s\S]*?sort: "name",\s*\}\)/);
  assert.match(page, /robots = workers\.filter\(isRobotPlace\)/);
  assert.match(page, /holderMachines\[item\.metadata\.name\]\)/);
  assert.match(card, /归厂商使用/);
  assert.match(page, /<RobotControls[\s\S]*?robots=\{entries\}[\s\S]*?chosen=\{chosenEntries\}[\s\S]*?power=\{power\}[\s\S]*?zh=\{zh\}[\s\S]*?showMessage=\{false\}[\s\S]*?showCount=\{entries\.length !== holderItems\.length\}[\s\S]*?showStop=\{false\}[\s\S]*?showHome=\{false\}[\s\S]*?\/>/);
  assert.match(page, /期望回位（\$\{chosenCount\} 台）/);
});

test("no page asks with window.confirm, which an embedded browser answers unseen", async () => {
  for (const file of ["astribot/pages/Stations.tsx", "astribot/pages/AdmissionRecords.tsx", "astribot/pages/useAdmissionActions.ts", "astribot/pages/NodeOperations.tsx", "astribot/pages/RobotModels.tsx", "admin/Addons.tsx"]) {
    assert.doesNotMatch(await readFile(new URL(`../src/${file}`, import.meta.url), "utf8"), /window\.confirm/);
  }
});
