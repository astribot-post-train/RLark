import assert from "node:assert/strict";
import test from "node:test";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as clusterActions from "../../dist/test/astribot/lib/clusterActions.js";
import * as storageClass from "../../dist/test/astribot/lib/storageClass.js";
import { copy } from "../../dist/test/i18n.js";
import { findAll, hookRuntime, jsxRuntime, loadPage, withParts } from "./hooks.mjs";

const { react, render } = hookRuntime();
const modules = {
  react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n,
  "../components/dialogKeyboard": { useEscape: () => {} },
  "../lib/clusterActions": clusterActions, "../lib/storageClass": storageClass,
  "../components/useAction": { useAction: () => ({ pending: false, error: "" }) },
  "./useStorageForm": {
    useStorageForm: () => ({ form: storageClass.storageClassToForm() }),
    useStorageFormOptions: () => ({ providers: [], clusters: [], errors: [] }),
  },
};
modules["../components/Modal"] = loadPage("../components/Modal.tsx", modules);

// The dialog with a press on its backdrop, and with one inside it that bubbles there.
function openDialog(component, props) {
  const parts = findAll(render(() => withParts(component(props))), () => true);
  const [backdrop] = parts.filter(({ props: { className } }) => className?.startsWith("modal-backdrop"));
  return {
    pressBeside: () => backdrop.props.onMouseDown({ target: backdrop, currentTarget: backdrop }),
    pressInside: () => backdrop.props.onMouseDown({ target: {}, currentTarget: backdrop }),
    dialog: parts.find(({ props: { role } }) => role === "dialog").props,
    close: parts.find(({ props }) => props["aria-label"] === "Close").props,
  };
}

test("a confirmation is dismissed by a press beside it, never by one inside it or while its action is sent", () => {
  const { ClusterActionConfirmDialog } = loadPage("ClusterActionConfirmDialog.tsx", modules);
  let closed = 0;
  const open = (pending) =>
    openDialog(ClusterActionConfirmDialog, { cluster: { name: "lab" }, action: "delete", zh: false, pending, error: "", onClose: () => { closed += 1; } });
  const idle = open(false);
  idle.pressInside();
  assert.equal(closed, 0);
  idle.pressBeside();
  assert.equal(closed, 1);
  const sending = open(true);
  sending.pressBeside();
  assert.deepEqual([closed, sending.close.disabled], [1, true]);
  assert.deepEqual([idle.dialog["aria-modal"], idle.dialog["aria-labelledby"]], ["true", "cluster-action-title"]);
});

test("a dialog that holds typed text stays open when its backdrop is pressed", () => {
  const { StorageClassCreatePage } = loadPage("StorageClassCreatePage.tsx", modules);
  const { ClusterRenameDialog } = loadPage("ClusterRenameDialog.tsx", modules);
  let closed = 0;
  const close = () => { closed += 1; };
  const storage = openDialog(StorageClassCreatePage, { copy: copy.en, onBack: close });
  const rename = openDialog(ClusterRenameDialog, { cluster: { id: "lab" }, clusters: [], zh: false, onClose: close });
  storage.pressBeside();
  rename.pressBeside();
  assert.equal(closed, 0);
  storage.close.onClick();
  rename.close.onClick();
  assert.equal(closed, 2);
});
