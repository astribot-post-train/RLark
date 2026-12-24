# Astribot IAM Deployment and Operations

Astribot IAM (`astribot-iam`) is the identity layer of the RLark console: human accounts, sessions, and audit live in the control plane's PostgreSQL under the `astribot_iam_*` tables, passwords are stored only as bcrypt hashes. With Scheme B, the install-time native credentials in `rlark-ui-auth` are not used for human sign-in or service-account provisioning. The Astribot release disables Gateway native username/password login with `--disable-native-login`; standalone Gateway deployments retain the default native login behavior.

## Current shape: IAM is the front door

Since 2026-11-25 the console's nginx (`astribot/release/rlark-ui.nginx.conf`) asks IAM's `/internal/admit` for page requests and `/internal/authorize` for requests matched by its `/api/` location. People sign in at `/login`: The prefixed login also keeps same-origin Fleet destinations under `/fleet/`. Fleet applies its own site permissions after login.

Host `192.168.60.173` is the office console. On that host only, `/fleet` redirects to `/fleet/`, the Fleet overview. `/fleet/` pages, API calls, and WebSockets are proxied to the site Fleet Dashboard at `http://fleet-dashboard.rlark.internal:33334`, keeping the browser Host, Origin, and Cookie, and dropping client `Authorization`, `X-Fleet-Run-Identifier`, `X-Fleet-Run-Secret`, `X-Fleet-Public-Proxy`, `Forwarded`, `X-Forwarded-For`, `X-Forwarded-Host`, `X-Forwarded-Port`, `X-Forwarded-Prefix`, `X-Forwarded-Proto`, `X-Forwarded-Server`, and `X-Real-IP`. Nginx allows the proxy when `GET /api/iam/session` accepts the RLark cookie; Fleet then authorizes the call. `/fleet/login` redirects to `/login?next=` only for a local `/fleet` path, and keeps that path's query. Any other host, an adjacent path such as `/fleet-extra`, or an external `next` is not proxied. The public prefix and the public Fleet proxy are unchanged.

- `/login` is a static page in the console image (`apps/rlark-ui/src/astribot/sign-in/`). On desktop, the **Sign in** form sits beside the product name and robot illustration in a centered panel. On narrow screens, the product panel sits above the form. Use **Show** or **Hide** to check the password. A failed attempt shows a localized message and enables **Sign in** again. A page asked for without a session is answered `302 /login?next=<address>`. After signing in from the home page (`/` or `/overview`) or directly at `/login`, administrators land at `/admin` and operators and viewers at `/`. These roles retain the deep links they can open. `next` is read as the rest of the query, so it has to be the last parameter. Opening `/login` leaves the current session in place. Successful sign-in replaces the previous session in that browser. Before navigating, the page verifies that the cookie resolves to the account that just signed in.
- The console image built by `astribot/release/rlark-ui.Dockerfile` sets `VITE_IAM_PORTAL=1`, which turns on the portal guard (`apps/rlark-ui/src/astribot/iam/portal.ts`). The guard:
  - starts every tab from the cookie's session (`GET /api/iam/session`): a new tab, a bookmark, or a tab that still holds an older token enters without the password again, and an unavailable IAM service shows a retry screen;
  - takes the console's own "Sign out" (the avatar menu or the Site nodes header): it revokes the session (`POST /api/iam/logout`), returns to `/login`, and asks the other tabs on the same origin to recheck the shared session. The next sign-in opens the new account’s default console. The login proxy also drops the old return address when a previously loaded console sends it after signing out. Deep links still resume after a session expires;
  - goes to `/login` after an API returns 401 or a sign-out in another tab, reloads after a sign-in in another tab, so that it starts from the new session, and rechecks the browser cookie when the browser restores a tab from its back/forward cache. Tabs with no active session go to `/login`; active tabs render the username and role from the refreshed session;
  - never shows the native RLark sign-in page.
- A console built another way (the stock `apps/rlark-ui` image) does not set the variable and keeps the native sign-in.
- A business call reaches the gateway with the role's service-account token, which nginx injects; the token the browser holds authorizes nothing by itself.
- `/api/iam/*` goes to IAM directly. `POST /api/v1/auth/login` is a business call like any other: IAM answers 401 without a session, and the Gateway, which the release runs with `--disable-native-login`, answers an administrator's 403 `native_login_disabled`.
- The account menu displays the username returned by IAM on both the workspace and the admin pages. After confirming the current IAM session, the portal sends administrators who open `/` or `/overview` to `/admin`, where the sidebar includes Identity & Access and Site Nodes. Direct links to other pages keep their existing routing.

## Internal and public paths

The complete configuration for the public `36.103.180.169:443` listener is [`astribot/release/fleet-5090-public.nginx.conf`](../../release/fleet-5090-public.nginx.conf). Use that file when redeploying 443: it is the key `nginx.conf` of the Secret `rlark-system/fleet-5090-public-config`, whose other key, `lab-layout.html.gz`, stays as it is. The navigation page (`/`, `/assets/` and `GET /api/services`) is passed read-only to `10.254.240.2:20000`. To change it, patch that one key on 10-0-2-57 as the cluster's administrator, wait until the Pod has it (about a minute), and once `nginx -t -c /conf/nginx.conf` passes in the container reload with `sh -c 'kill -HUP 1'`. `rlark-fleet-public.Caddyfile` is a candidate configuration for the shared HTTPS entry feature and does not describe the live 443 listener. It passes everything under `/rlark/` on to `10.254.240.1:18081`, whose server ([`rlark-ui.public-server.nginx.conf`](../../release/rlark-ui.public-server.nginx.conf)) alone holds the page and API allowlists.

Deploy the same immutable `rlark-ui` image digest for both entries. Its internal server serves the full console at `/` and `/rlark/`, keeps existing root-path bookmarks working, and retains the vendor machine UI on `:5141`. Its VPN-facing server listens on container port `18081`, published at `10.254.240.1:18081` on the VPN interface. The public listener uses the same image assets and explicit page and API allowlists while the internal listener retains its existing policy. One Vite build supplies both paths. The public proxy prefixes the authorized HTML shell's asset references, sets its browser base and marks it as the public edition (`rlark-edition`), which shows job summaries and the station inventory only; the internal `/rlark/` stays the full console. Lazy chunks and CSS resolve dependencies relative to the loaded asset. Browser routing, API calls, WebSocket URLs and login redirects stay under `/rlark/`. The public server denies anonymous and ordinary-user access to administrator-only pages and APIs. The public IAM session cookie retains `Path=/rlark/`; the internal session remains root-scoped for Fleet entry. The office listener at `:20005` exposes Fleet under `/fleet/` and the RLark login page at `/rlark/login`; its `fleet_office_session` cookie uses `Path=/`, and the proxy does not forward a same-domain `astribot_session`. Compare the running image ID after rollout and retain the previous image and startup configuration for rollback.

The public edge redirects only GET and HEAD requests for the exact paths `/rlark/admin` and `/rlark/admin/` to `/rlark/admin/stations`. Other `/rlark/admin...` paths remain unavailable. That public server mounts sign-in (`/rlark/login` and its images), the station page `/rlark/admin/stations`, the scan settings page `/rlark/admin/stations/network` (a refresh stays on that page), scripts under `/rlark/assets/`, and these calls: `POST /rlark/api/iam/login`, `POST /rlark/api/iam/logout`, `GET /rlark/api/iam/session`, `GET /rlark/api/v1/station/stations`, station `body-state` and `operations` reads, camera snapshot or stream reads, and the administrator API allowlist described below. The stream is a WebSocket. An account without a page here, such as an operator or a viewer, gets a 403 page that says so and links to sign-in. Protected pages and API requests use the administrator-specific `/_iam_admin_page` and `/_iam_admin_api` checks. IAM authorizes the path without `/rlark`, while the browser and outer proxy keep the prefix. The session cookie uses `Path=/`, which also allows Fleet's direct `/fleet/` entry.

The administrator API allowlist admits site-network reads and scan configuration, scan start/status, robot power, pose, holder, locate-call, locate-call mute and machine-restart request routes by method and path. These requests pass through `/_iam_admin_api` and are forwarded only to the configured RLark Gateway after IAM returns an administrator credential. The UI exposes scan setup and robot actions with the write response shown as a receipt. Machine restart and locate-call mute remain separately allowlisted Gateway operations and are not exposed by this station UI. The station-operator upstream is not selected for these API requests.

The shared UI container sets `STATION_OPERATOR_URL=http://astribot-station-operator:8094` on the private Compose network. The allowlisted station and camera reads reach that service when the internal IAM authorization response selects `station-operator`. Every other station or camera read that IAM admits goes to the RLark Gateway (`RLARK_GATEWAY_URL`). Incoming request headers cannot select the upstream. IAM answers 503 to a call it would admit but has no upstream token for, so neither proxy forwards it.

The public administrator station page reads the paginated inventory without fetching cluster, node, or machine management lists, and it does not follow the Node event stream. A robot detail reads body state using the registered cluster ID and Node UID on its station record, so it does not depend on the management Cluster list. Power, driver, pose, stop, roll call and holder controls use inventory metadata and show the write response, including failures, as the receipt. The shared UI container sets RLARK_GATEWAY_URL to the internal RLark gateway for the inventory, camera reads and administrator API allowlist. The name-sorted station inventory includes the labels and camera metadata used by the robot cards and summary. IAM must authorize each request and supply its administrator credential.

The same IAM-selected upstream serves read-only camera status, JPEGs and WebSocket streams for head, torso and both wrists. A public administrator card uses its inventory camera report and the WebSocket stream. A robot-operator card shows JPEG snapshots of those four views for a bound robot even when the station list has no camera report. A view the report marks missing is not requested. The operator does not gain the administrator's scan, holder, vendor page, call or rejoin.

Anything outside the page and API allowlists under `/rlark/` is 404. This includes the management console, IAM user administration, native `/api/v1/auth/login`, upgrade jobs, system configuration, certificates, `GET /api/v1/robot-ssh`, pod terminals, and the vendor page on port 5141. Port 51821 and the internal station registration stay as they are.

## Authorization policy

The Astribot IAM evaluates the embedded `apps/rlark/astribot/authorization/policy.csv` for the administrator, operator and viewer roles. This policy covers console pages and IAM-admitted business requests. The Gateway keeps its own authorization and resource validation. Existing accounts, sessions and role assignments remain in PostgreSQL.

When enabled, the `robot-operator` role opens `/admin/stations` and is redirected there from other console pages. It can read enrolled station nodes in currently registered member clusters, robot body state, and camera snapshots or live video. Its writes are power and driver state, hold-to-home and stop requests, and single-machine restart. IAM and the dedicated station gateway both enforce the same policy.

Review changes to HTTP methods, paths and roles in the policy file. Requests with no match are denied and explicit denials take precedence. Run the policy tests from the repository root.

```bash
go -C apps/rlark test ./astribot/authorization ./astribot/iam
```

### Station operator deployment and verification

The station gateway serves the separate station console. Nginx routes only authorized station-operator requests to the gateway on the internal Compose network. IAM issues a 30-second Ed25519 credential bound to the exact HTTP method and URI. The gateway has the public key, the management inventory credential, and access to member-reader credentials. The dispatcher runs separately and has access to the distinct member-writer credentials. Store each member credential using the existing station member Secret naming scheme, with the cluster ID ownership annotation, a CA-validated kubeconfig, the service account namespace, name and UID, and its token audience. Arrange rotation before expiration. Migration 002 preserves earlier role assignments.

1. Prepare the management workspace with `rlarkctl release station-operator management -e <environment> --tree <candidate-archive>`. Issue both management kubeconfigs with `rlarkadm identity issue --station-operator --kcp-kubeconfig <current-admin-kubeconfig> --kcp-server <component-facing-url> --output-dir <protected-identity-dir>`. Verify each identity can read its intended resources and is forbidden from reading the other credential store or mutating unrelated resources.
2. For each active member in the intended scope, run `rlarkctl release station-operator member -e <environment> --tree <candidate-archive> --cluster <id> --kubeconfig <member-admin-kubeconfig>`. The command verifies the administrator kubeconfig refers to the registered cluster, applies the [member admission policy](../../release/station-operator/member-writer-policy.yaml), and checks a protected-field dry-run before publishing separate member credentials. The member API must support `admissionregistration.k8s.io/v1` ValidatingAdmissionPolicy. Store the IAM PKCS#8 Ed25519 private key in the protected IAM directory and give the station gateway only its public key. Use a separate key from the workload submission key.
3. Create the shared, immutable member scope before starting the companion services. The selected list binds each name to its current management Cluster UID. Run the following from the prepared release directory, substituting your environment, candidate archive, and selected member ID.

   ```bash
   rlarkctl release station-operator scope -e environments/live.yaml --member rlark-robot-s1u-01
   ```

   Repeat `--member` to add other verified members to the same initial scope. Use `--all` instead of member flags for an all-member rollout. For a selected scope, the console release checks the reader and writer credentials plus admission behavior for each selected active registration; a delisted one is skipped, and a missing or replaced one stops it. Set `STATION_OPERATOR_CANARY_USER_ID` when limiting sign-in to one test account. Leave it unset for all accounts already assigned the Robot Operator role. The gateway filters inventory and rejects out-of-scope access. The dispatcher rechecks scope before delivering commands or renewing holds. Recreated clusters with the same name must be authorized with their current UID. A missing or invalid scope disables station reads and command delivery. Repeating the same scope command is safe. To change a scope, first disable station-operator IAM admission, stop both companion services, and let in-flight device actions settle. Then have the management configuration process replace the immutable scope, repeat the admission checks, and restart the companions before enabling IAM again.

4. Start the companion Compose services using the release image digest. Deploy the matching S1U power service and node tuner, then verify that each advertises the current Node UID. The console is disabled by default. `STATION_OPERATOR_URL` (`http://astribot-station-operator:8094`) is always set: the compose file refuses an environment without it. Set `STATION_OPERATOR_SIGNING_KEY` to the mounted key path after the dependencies are ready. Set `STATION_OPERATOR_CANARY_USER_ID` to the stable IAM ID of the designated operator account before canary rollout. The console release stage verifies the reader and writer credentials and the protected-field denial for every active member in the configured scope before enabling IAM. Removing the signing key and rolling IAM disables admission again.
5. Before promotion, verify both console origins with the designated operator, an administrator, and a viewer. Check the station landing page, logout, role switching in one browser, denial of other business routes, and denial of viewer writes. Use a simulator for replacement, duplicate requests, command delivery and device guard checks.

HTTP 202 acknowledges an immutable command record or a hold renewal. The console shows queued, dispatched, and device-reported outcomes. The actor who submitted a request can poll that request ID. Timeouts indicate that completion could not be observed. A command not delivered within 45 seconds of its submission is never sent, and shows as expired or refused. Commands and their results are deleted after one day. Dispatcher success indicates submission to the member API. The power service observes the requested state, pose reports arrival or stopping, and restart completion requires evidence of a subsequent boot. The gateway returns 409 for a different restart request while a reservation for the same Node UID is pending. Retrying the original request ID within those 45 seconds returns its existing receipt. A later retry gets 409, and the console uses a new request ID for the next press. A batch is answered within 10 seconds, with 503 for each robot whose record could not be confirmed by then.

Hold-to-home applies to one robot at a time. A press reserves the gesture, and the first successful renewal arms it. Release, cancelled pointer input, a hidden tab, or losing browser focus ends renewal. The member device enforces a three-second monotonic deadline locally even during a disconnect. Only a newer lease revision can renew an unexpired hold. Old observations and wall-clock adjustments cannot renew it. The existing occupation, emergency stop, and maintenance checks continue to apply. Keep the desktop and device clocks synchronized.

The camera wall plays bounded MJPEG connections at three frames per second, up to twelve tiles per page. Each reconnect authenticates and verifies the current Node UID again. Verify a lost network connection stops renewing a hold and that a replaced node sees neither the old motion nor the old video.

```bash
go -C apps/rlark test ./astribot/authorization ./astribot/iam ./astribot/stationops
```

## Components and files

| Component | Location |
| --- | --- |
| IAM service (Go) | `apps/rlark/astribot/iam/`, entrypoint `apps/rlark/astribot/cmd/astribot-iam` |
| Portal guard and console page | `apps/rlark-ui/src/astribot/iam/` (`portal.ts`; the admin console's "Identity & Access" page, `/admin/iam`) |
| Sign-in page | `apps/rlark-ui/src/astribot/sign-in/` (`build.mjs` makes it one file, `login.html`, in the console image) |
| Release wiring | `astribot/release/rlark.Dockerfile` (IAM is one of the programs of its image), `astribot/release/rlark-ui.Dockerfile`, `astribot/release/images`, `astribot/release/control-plane/rlark.compose.yaml`, `astribot/release/rlark-ui.nginx.conf` and the `rlark-ui.*.nginx.conf` beside it |
| Service-account provisioning | `astribot/release/iam-provision.sh` (bootstraps service-account Secret hashes through Kubernetes; plaintext tokens are written only to `${R}/iam/upstream-tokens.json`, mode 0600) |

In compose, `astribot-iam` listens on 8081 inside the internal network only, with no host port; `rlark-ui` forwards via `ASTRIBOT_IAM_URL`. The service's image is `ASTRIBOT_IAM_IMAGE`, which the release writes into the env file; compose refuses a file without it. The gateway's `19000` stays as is (Fleet depends on it); tighten its sources later with a network policy.

Gateway stores only the SHA-256 hex digest in the management-namespace Secret `rlark-service-account-<name>` under `data.token-sha256`; the bearer token is `rlsa.<name>.<random>` and exists in plaintext only in the mode-0600 IAM token file.
Set `RLARK_MANAGEMENT_NAMESPACE` to the namespace used by the Gateway's `--kube-namespace` setting when it is not `default`; the provisioning script must target the same namespace.

## First deployment

Before applying a release that records workload submitters, run `sudo env R=/home/cailiang/.local/share/rlark-runtime astribot/release/iam-provision.sh --submission-keys-only` on the management host. This step is safe to repeat and reuses the existing key pair. Back up `${R}/iam/submission-private.pem` (mode 0600) with the IAM upstream credentials. The Gateway mounts only `submission-public.pem`.

For Job and Workflow creation, IAM signs a short-lived assertion with the user ID and username. The Gateway verifies its signature, expiry, route, and service account, then records `rlark.io/submitted-by` and `rlark.io/submitter-id`. Gateway writes preserve these annotations on edits. During a mixed-version rollout, a request from a shared account without an assertion can still submit jobs, with no human attribution. Roll Gateway, the controller manager, IAM, and the console together, then verify that two different users and a Workflow-generated job have the expected submitters.

1. Ship a normal release (`astribot/release/build.sh` + `rlarkctl release apply`). The apply console stage starts `astribot-iam` and then `rlark-ui`; first startup creates the tables (`astribot_iam_users/sessions/audit/schema_migrations`, guarded by an advisory lock) and bootstraps the two default accounts.
2. Provision the upstream service accounts on the management machine as root (the script writes the token hashes directly to management-namespace Secrets without using native login; rerun with `--rotate-upstream-tokens` to rotate):

   ```bash
   sudo env R=/home/cailiang/.local/share/rlark-runtime \
     astribot/release/iam-provision.sh
   ```

3. Restart IAM once so it reads the token file, together with the console (nginx resolves the address at startup):

   ```bash
   sudo docker compose -p rlark -f /var/lib/rlark/rlark.compose.yaml \
     --env-file /var/lib/rlark/control-plane.env up -d --no-deps astribot-iam rlark-ui
   ```

4. Verify from the management machine: a page without a session is sent to the portal, and signing in answers.

   ```bash
   curl -s -o /dev/null -D - http://127.0.0.1/ | grep -iE '^(HTTP|location)'   # 302, Location: /login?next=/
   curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1/api/v1/auth/login   # 401 from IAM
   ```

   The service's own `/healthz` is on the container network (`docker exec rlark-ui wget -qO- http://astribot-iam:8081/healthz`). Then open `http://<console>/`: the sign-in page; **Identity & Access** (`/admin/iam`) is the administrator's, signed in with `admin / astribot`.

## Default accounts and first password change

| Account | Initial password | Role |
| --- | --- | --- |
| `admin` | `astribot` | admin |
| `user` | `123` | operator |

Both defaults are weak: change them right after the first sign-in under **My profile → Change password** (new passwords are at least 8 characters). An administrator resetting another user's password needs no old password, and the reset revokes all of that user's sessions.

## Day-2 operations

The Astribot console sidebar displays the Astribot and RLark logos in both light and dark themes. The compact sidebar shows the Astribot mark.

- Administrators manage accounts under **Identity & Access → Users**. The assignable roles are Admin, Operator, and Viewer. Robot Operator appears when the station signing key is configured. During a canary, only the designated account can sign in with that role. Existing assignments remain in PostgreSQL when the role is disabled.
- Ship the console, IAM and Gateway from the same compatible release. During an upgrade, an unrecognized account role is displayed as **Unknown role** so the user list stays available.
- The `rlark-ui` image build checks that both the administrator and Robot Operator entry pages reference JavaScript and CSS files present in the image. A missing entry bundle or stylesheet stops the build before the image can be published.
- **Create user** opens a side panel above the console header. Use the close button, **Cancel**, or Escape to return to the user list.
- Use the **Role** and **Status** dropdowns above the user list to filter accounts. Each dropdown has a down arrow on the right in both themes.
- **Audit**: the "Audit" page records successful and failed sign-ins, sign-outs, user create/edit/delete, password resets and changes, and authorization denials; filter by actor, action, result, and time.
- **Sessions**: sessions last 7 days; a password change, reset, disable, or revoke invalidates the affected sessions immediately. Established WebSocket terminals are untouched until their next handshake.
- **Rolling IAM, the sign-in page, or the portal guard alone**: `astribot-iam` is one program of the image built from `astribot/release/rlark.Dockerfile`, and the console image builds from `astribot/release/rlark-ui.Dockerfile`. Run the tests first (`go -C apps/rlark test ./astribot/authorization ./astribot/iam`): the image build does not. Publish each image into the control plane's pull registry by digest, name it in the release's `images` under `astribot-iam` or `rlark-ui` alone, so the other programs of the image keep theirs, and run `rlarkctl release apply`: the console stage makes `astribot-iam` anew and then `rlark-ui` (nginx resolves the address at startup). Rolling IAM signs nobody out: the sessions are in PostgreSQL.
- **Upstream token rotation**: run `iam-provision.sh --rotate-upstream-tokens`; it atomically replaces the token file after applying new SHA-256 hashes to the service-account Secrets. Restart `astribot-iam` so it reads the new credentials. IAM stores only hashes of its own sessions; the upstream token file is the only plaintext on disk — keep it at 0600 and include it in backups or rotate per above.
- **Recovering the console after a host reboot** — If the home page responds with 500 and `/api/iam/session` with 502, check that IAM and Gateway are running. Restart `rlark-ui` with `docker restart rlark-ui` so nginx resolves their current container addresses. Without a cookie, the home page should redirect to `/login` and the session endpoint should respond with 401.

- **Database rollback errors**. If IAM startup reports `roll back IAM transaction`, the startup output includes both the migration failure and the PostgreSQL rollback failure.

## Backup and recovery

The control plane PostgreSQL's regular backups already cover the three `astribot_iam_*` tables; restoring the database restores every account and session (sessions expire naturally by `expires_at`). `${R}/iam/upstream-tokens.json` is not in the database — back it up separately or rotate as above.

## Rollback

`rlarkctl release apply --back` walks the stages backwards and takes `astribot-iam` and `rlark-ui` back to the previous versions together; the `astribot_iam_*` tables are kept. A rollback to a release that predates Scheme B may re-enable native Gateway login, so keep the release boundary consistent with the intended IAM-only deployment.

## Known limitations

- Every human account is managed by IAM, and the native sign-in page is not reachable in the Astribot release.
- Administrators can open the admin console. Operators and viewers are redirected to `/` when they request an admin page.
- `/internal/authorize` trusts callers that can reach the IAM container network. A caller there with a valid session can obtain that role's upstream token, so IAM must not publish a host port.
- If IAM does not confirm session revocation during sign-out, the browser dismisses only that session. Its server-side credential may remain valid until revocation or expiry. A delayed logout or a page visit to `/login` leaves any newer session intact.
- With IAM down the console's pages and business calls answer 5xx from nginx; the sign-in page is static and still loads, and signing in fails until IAM is back.
- IAM does not change RLark's tenancy/ownership model; users of the same role see the same business resources as before.
- The Gateway machine API remains accessible to authorized service accounts on port 19000.
- No SSO/OIDC yet; failed sign-ins back off per account+IP (5 failures lock for 30 seconds).

The public station detail exposes GET hardware-summary and hardware-history under the node path through administrator IAM authorization. The history query accepts fixed fields only. Guest station access is unchanged.
