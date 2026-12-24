import React from "react";
import ReactDOM from "react-dom/client";
import App from "./App";
import "./styles.css";
import "./astribot/styles.css";
import { isMockMode } from "./config";
import {
  enterIamPortal,
  iamPortalEnabled,
  type PortalAuthState,
} from "./astribot/iam/portal";

const root = ReactDOM.createRoot(document.getElementById("root")!);

function render(iamState?: PortalAuthState) {
  root.render(
    <React.StrictMode>
      <App iamState={iamState} />
    </React.StrictMode>,
  );
}

function start() {
  if (iamPortalEnabled()) {
    // Nothing but a status placeholder exists until the session check answers,
    // so no native sign-in form can flash before the portal decides.
    render({ status: "loading" });
    void enterIamPortal().then(render);
  } else {
    render();
  }
}

// The mock fixtures load only in mock mode, so they stay out of the production bundle.
if (isMockMode) {
  void import("./mockBackend").then((mock) => {
    mock.installMockBackend();
    start();
  });
} else {
  start();
}
