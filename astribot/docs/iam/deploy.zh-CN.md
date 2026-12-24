# Astribot IAM 部署与运维

Astribot IAM（`astribot-iam`）是 RLark 控制台的身份层：人类账号、会话和审计存在控制面 PostgreSQL 的 `astribot_iam_*` 表里，密码只存 bcrypt 哈希。方案 B 下，`rlark-ui-auth` 中安装时生成的原生凭据不用于人类登录或服务账号供给。Astribot 发布版通过 `--disable-native-login` 禁用 Gateway 用户名/密码登录；独立 Gateway 部署默认仍保留原生登录。

## 当前形态：IAM 是主入口

自 2026-11-25 起，控制台的 nginx（`astribot/release/rlark-ui.nginx.conf`）对页面请求询问 IAM 的 `/internal/admit`，对命中 `/api/` location 的请求询问 `/internal/authorize`，人们在 `/login` 登录： 前缀登录也保留同源 `/fleet/` 下的 Fleet 回跳地址。登录后由 Fleet 检查场站权限。

`192.168.60.173` 是办公室控制台。只有这个 Host 上，`/fleet` 会跳到 Fleet 总览 `/fleet/`。`/fleet/` 的页面、API 和 WebSocket 代理到站点 Fleet Dashboard `http://fleet-dashboard.rlark.internal:33334`，保留浏览器的 Host、Origin 和 Cookie，并去掉客户端带来的 `Authorization`、`X-Fleet-Run-Identifier`、`X-Fleet-Run-Secret`、`X-Fleet-Public-Proxy`、`Forwarded`、`X-Forwarded-For`、`X-Forwarded-Host`、`X-Forwarded-Port`、`X-Forwarded-Prefix`、`X-Forwarded-Proto`、`X-Forwarded-Server` 和 `X-Real-IP`。Nginx 在 `GET /api/iam/session` 接受 RLark Cookie 后放行，随后由 Fleet 自己鉴权。`/fleet/login` 只有在 next 是本站 `/fleet` 路径时才跳到 `/login?next=`，并保留该路径原来的查询。其他 Host、`/fleet-extra` 这类相邻路径，或外部 next，都不会进入这条代理。公网前缀和公网 Fleet 代理保持原样。

- `/login` 是控制台镜像里的静态页（`apps/rlark-ui/src/astribot/sign-in/`）。桌面端的登录页居中呈现，产品名称和机器人配图位于「登陆」表单左侧。窄屏上，品牌区位于表单上方。点击 **显示** 或 **隐藏** 可以核对密码。登录失败时，页面会显示本地化提示，并恢复 **登录** 按钮。没有会话时访问页面，得到 `302 /login?next=<原地址>`。从首页（`/` 或 `/overview`）或直接打开 `/login` 登录时，管理员进入 `/admin`，操作员和只读用户进入 `/`。这些角色可保留其有权打开的深链接。`next` 读取的是查询串余下的全部内容，因此它必须是最后一个参数。打开 `/login` 会保留当前会话。登录成功会替换该浏览器的旧会话，页面在跳转前会确认 Cookie 对应刚登录的账号。
- 由 `astribot/release/rlark-ui.Dockerfile` 构建的控制台镜像设置了 `VITE_IAM_PORTAL=1`，由此启用门户守卫（`apps/rlark-ui/src/astribot/iam/portal.ts`）。守卫会：
  - 让每个标签页都以 cookie 的会话为准启动（`GET /api/iam/session`）：新标签页、书签，或还存着旧 token 的标签页，都不用重新输入密码；IAM 不可用时显示可重试的提示。
  - 接管控制台自己的「退出登录」（头像菜单或场站节点页页头）：撤销会话（`POST /api/iam/logout`），回到 `/login`，并通知同源的其他标签页重新校验共享会话。下一次登录进入新账号的默认控制台。如果已经打开的旧版控制台在退出后仍带上原页面地址，登录代理会丢弃该地址。会话过期后重新登录仍会返回原页面；
  - 接口返回 401 或其他标签页退出时回到 `/login`；其他标签页登录后重新加载，从新会话开始；浏览器从前进/后退缓存恢复时，重新校验 Cookie。没有有效会话时回到 `/login`。有有效会话时，界面按该会话的账号和角色重新渲染；
  - 从不显示 RLark 原生登录页。
- 以其他方式构建的控制台（原生的 `apps/rlark-ui` 镜像）不设置该变量，保留原生登录。
- 业务调用到达网关时带的是该角色的 service account token，由 nginx 注入；浏览器持有的 token 本身不授权任何操作。
- `/api/iam/*` 直接转给 IAM。`POST /api/v1/auth/login` 和其他业务调用一样：没有会话时 IAM 返回 401；发布版的 Gateway 带 `--disable-native-login`，对管理员的请求返回 403 `native_login_disabled`。
- 业务页和管理后台的账号菜单均显示 IAM 会话返回的用户名。门户确认当前 IAM 会话后，将打开 `/` 或 `/overview` 的管理员送到 `/admin`，左侧显示「身份与访问」和「场站节点」等管理入口。其他页面的直达链接沿用原有路由。

## 内网与公网路径

公网 `36.103.180.169:443` 监听器的完整配置以 [`astribot/release/fleet-5090-public.nginx.conf`](../../release/fleet-5090-public.nginx.conf) 为准，重新部署 443 时使用该文件：它是 Secret `rlark-system/fleet-5090-public-config` 的 `nginx.conf` 键，另一个键 `lab-layout.html.gz` 保留不动。根路径导航页（`/`、`/assets/` 与 `GET /api/services`）只读反代到 `10.254.240.2:20000`。换法：在 10-0-2-57 上用集群管理员身份只改这一个键，等它同步进 Pod（约一分钟），容器里 `nginx -t -c /conf/nginx.conf` 通过后 `sh -c 'kill -HUP 1'` 重载。`rlark-fleet-public.Caddyfile` 是共享 HTTPS 入口功能的候选配置，不代表 443 现网配置。它把 `/rlark/` 下的请求都转给 `10.254.240.1:18081`，页面和 API 白名单只写在那个服务器（[`rlark-ui.public-server.nginx.conf`](../../release/rlark-ui.public-server.nginx.conf)）里。

两个入口部署同一个不可变的 `rlark-ui` 镜像摘要。内网服务器在 `/` 和 `/rlark/` 提供完整控制台，继续支持已有根路径书签，并保留 `:5141` 机器人厂商页面。VPN 公网服务器监听容器端口 `18081`，仅发布到 VPN 地址 `10.254.240.1:18081`。公网监听复用相同静态资源和显式页面/API 白名单，内网监听保持现有策略。两个入口共用一次 Vite 构建产物。公网代理为授权后的 HTML 资源引用添加路径前缀、设置浏览器路径前缀，并标为公网版（`rlark-edition`）：只显示任务摘要和场站清单；内网的 `/rlark/` 仍是完整控制台。懒加载模块和 CSS 相对于已加载资源解析依赖。浏览器路由、API、WebSocket 和登录重定向都保留在 `/rlark/` 下。公网服务器会拒绝匿名和普通用户访问管理员页面及 API。公网 IAM 会话 Cookie 保留 `Path=/rlark/`，内网会话继续使用根路径，以兼容 Fleet 入口。办公室 `:20005` 监听器在 `/fleet/` 提供 Fleet，并在 `/rlark/login` 提供 RLark 登录页；`fleet_office_session` 使用 `Path=/`，代理不会转发同域另一个端口上的 `astribot_session`。上线后核对运行镜像 ID，并保留先前镜像和启动配置用于回滚。

公网边缘只将精确路径 `/rlark/admin` 和 `/rlark/admin/` 的 GET、HEAD 请求重定向到 `/rlark/admin/stations`。其他 `/rlark/admin...` 路径仍不可访问。公网服务挂载登录页（`/rlark/login` 及其图片）、场站页 `/rlark/admin/stations`、扫描设置页 `/rlark/admin/stations/network`（刷新后仍停在该页）、`/rlark/assets/` 下的脚本，以及这些调用：`POST /rlark/api/iam/login`、`POST /rlark/api/iam/logout`、`GET /rlark/api/iam/session`、`GET /rlark/api/v1/station/stations`、场站 `body-state` 与 `operations` 的读、相机快照或视频流的读，以及下文列出的管理员 API。视频流是 WebSocket。在这里没有页面的账号（如操作员、只读用户）看到一个写明原因、可去登录页的 403 页面。受保护页面和 API 请求分别使用管理员专用的 `/_iam_admin_page` 与 `/_iam_admin_api` 检查。IAM 授权时去掉 `/rlark`，浏览器和外层代理保留此前缀。会话 Cookie 使用 `Path=/`，Fleet 可直接通过 `/fleet/` 入口访问。

管理员 API 白名单按方法和路径开放站点网络读取与扫描配置、发起/查询扫描、机器人电源、姿态、归属、定位呼叫、静音定位呼叫和整机重启请求。这些请求经过 `/_iam_admin_api`，且只有 IAM 返回管理员凭据后才转发到配置的 RLark Gateway。UI 提供扫描配置和机器人操作，并显示写接口响应作为回执。整机重启和静音定位呼叫仍是单独白名单 Gateway 操作，场站 UI 不提供这些操作。上述 API 不会选择 `station-operator` 上游。

共享 UI 容器在私有 Compose 网络中设置 `STATION_OPERATOR_URL=http://astribot-station-operator:8094`。内部 IAM 授权响应选中 `station-operator` 时，白名单内的场站和相机读取转发到该服务。IAM 放行的其他场站和相机读取都转发到 RLark Gateway（`RLARK_GATEWAY_URL`）。入站请求头无法选择上游。本应放行但 IAM 没有对应上游令牌的请求，IAM 返回 503，两个代理都不会转发。

公网管理员场站页读取分页场站清单，不请求集群、节点或机器管理列表，也不跟随 Node 事件流。打开机器人详情时，本体状态读取使用场站记录上的注册集群 ID 和 Node UID，不依赖管理面的 Cluster 清单。电源、驱动、姿态、停止、点名和归属操作使用清单元数据，并将写接口响应（含失败）显示为回执。共享 UI 容器的 RLARK_GATEWAY_URL 指向内网 RLark 网关，供清单、相机读取和管理员 API 白名单使用。按名称排序的场站清单附带机器人卡片与统计所用的标签和相机元数据。IAM 必须批准每个请求并提供管理员凭据。

相机状态、头部、躯干和双腕的 JPEG 与 WebSocket 流同样按 IAM 选择上游，只允许读取。公网管理员卡片使用场站清单里的相机报告和 WebSocket 流。机器人操作员卡片在机器人在线时显示这四路的 JPEG 抽帧，即使场站清单没有相机报告；报告标明没有的那一路不请求。操作员不因此获得管理员的扫描、占用切换、厂商页面、呼叫或重新接入。

`/rlark/` 下不在页面和 API 白名单中的地址均为 404。这包括管理控制台、IAM 用户管理、原生 `/api/v1/auth/login`、升级任务、系统配置、证书、`GET /api/v1/robot-ssh`、Pod 终端，以及 5141 端口上的厂商页面。51821 端口和内网站点注册保持原样。

## 授权策略

Astribot IAM 执行内嵌的 `apps/rlark/astribot/authorization/policy.csv`，为管理员、操作员和只读用户校验控制台页面和经过 IAM 的业务请求。Gateway 继续执行自己的授权和资源校验。已有账号、会话和角色分配继续存放在 PostgreSQL。

启用后，`robot-operator` 只可打开 `/admin/stations`，访问其他控制台页面会跳回场站页。它可以读取当前已注册成员集群中已入网的场站节点、机器人本体状态、相机快照和实时视频。写操作限于电源与驱动状态、按住回位与停止请求，以及单台整机重启。IAM 和独立场站网关均执行同一份策略。

调整 HTTP 方法、路径和角色时评审策略文件。无匹配规则时拒绝，显式拒绝优先。在仓库根目录运行以下命令验证策略。

```bash
go -C apps/rlark test ./astribot/authorization ./astribot/iam
```

### 机器人操作员部署与验收

场站网关服务于独立场站页。Nginx 仅将通过授权的机器人操作员请求转发到内部 Compose 网络上的场站网关。IAM 签发有效期为 30 秒、与准确 HTTP 方法和请求地址绑定的 Ed25519 凭据。场站网关持有公钥、管理面清单读取凭据和成员集群读凭据的访问权。派发器独立运行，只能访问单独的成员集群写凭据。成员凭据沿用场站成员 Secret 的命名规则，包含集群 ID 归属注解、校验 CA 的 kubeconfig、服务账号的命名空间、名称和 UID，以及令牌受众。令牌过期前须轮换。迁移 002 保留原有角色分配。

1. 用 `rlarkctl release station-operator management -e <环境> --tree <候选源码归档>` 准备管理面。通过 `rlarkadm identity issue --station-operator --kcp-kubeconfig <当前管理员配置> --kcp-server <组件访问地址> --output-dir <受保护的身份目录>` 签发两套 KCP kubeconfig。逐一核验两套身份的允许权限，并验证无法读取另一身份的凭据或修改无关资源。
2. 对配置范围内的每个活跃成员执行 `rlarkctl release station-operator member -e <环境> --tree <候选源码归档> --cluster <集群 ID> --kubeconfig <成员管理员配置>`。命令核对管理员配置确实对应已注册的集群，安装[成员准入策略](../../release/station-operator/member-writer-policy.yaml)，再以 dry-run 确认受保护字段写入被拒绝，最后分别下发成员读、写凭据。成员 API 必须支持 `admissionregistration.k8s.io/v1` 的 ValidatingAdmissionPolicy。独立的 IAM PKCS#8 Ed25519 私钥存放在受保护 IAM 目录中，场站网关仅挂载公钥。该密钥与工作负载提交签名密钥分开。
3. 启动独立服务前，建立网关、分发器和发布共用的不可变成员范围。名单将成员名称绑定到当前管理面 Cluster UID。在准备好的发布目录中执行以下命令，并替换实际的环境、候选归档和灰度成员 ID。

   ```bash
   rlarkctl release station-operator scope -e environments/live.yaml --member rlark-robot-s1u-01
   ```

   首次设定范围时，可重复传入 `--member` 纳入其他已验证成员。全量发布时用 `--all`，不传成员名单。使用成员名单时，控制台发布校验名单中每个活跃成员（已下架的跳过，缺失或被重建的会停下）的读写凭据与准入策略。仅开放给单个测试账号时设置 `STATION_OPERATOR_CANARY_USER_ID`，开放给所有已经分配机器人操作员角色的账号时留空。网关对场站清单做范围过滤，并拒绝访问范围外的成员；分发器在交付指令和续租时再次校验。成员同名重建后，需要用新的 Cluster UID 重新授权。范围配置丢失或无效时，场站读取和指令交付停止。相同范围可以重复提交。变更范围时，先关闭 IAM 角色准入、停止两个独立服务并等待在途设备操作结束，再通过管理面配置流程替换不可变范围，重新验证准入并启动独立服务，最后重新启用 IAM。

4. 使用发布镜像摘要启动独立 Compose 服务。部署配套的 S1U 电源服务和节点 tuner，检查它们均报告当前 Node UID。默认关闭角色。`STATION_OPERATOR_URL`（`http://astribot-station-operator:8094`）始终要设置：没有它，compose 文件会报错。在依赖就绪后，将 `STATION_OPERATOR_SIGNING_KEY` 设置为已挂载私钥的路径。灰度前，用 `STATION_OPERATOR_CANARY_USER_ID` 限定到指定操作员账号的稳定 IAM ID。控制台发布阶段会先逐一核验配置范围内活跃成员的读写凭据与受保护字段拒绝，再启用 IAM。移除签名密钥配置并滚动更新 IAM，即可关闭准入。
5. 扩大范围前，用指定机器人操作员、管理员和只读账号验收两个控制台入口。检查场站落地页、退出、同一浏览器切换角色、其他业务路由拒绝和只读账号写入拒绝。用模拟设备验证节点替换、重复请求、指令派发和设备安全检查。

HTTP 202 表示已写入不可修改的指令记录或已续期回位。控制台分别显示入队、派发和设备反馈，只有提交者可以按请求 ID 查看反馈。观察超时表示仍未拿到完成确认。提交后 45 秒内没有派发的指令不会再发出，显示为已过期或被拒绝。指令和结果保留一天后删除。派发成功仅代表成员 API 已接收指令。电源控制由设备确认达到期望状态。回位由设备报告到达或停止，重启则要看到设备再次启动的证据。同一个 Node UID 已有待处理重启时，其他请求 ID 返回 409，原请求 ID 在这 45 秒内重试返回已有回执，之后重试返回 409，控制台下次按下时换用新的请求 ID。批量操作在 10 秒内应答，届时未能确认写入记录的机器人返回 503。

按住回位一次只操作一台。首次按下会登记本次按键，首次续期成功后才允许设备动作。松开、指针取消、标签页隐藏或浏览器失焦会结束续期。即使断网，设备也会按本地单调时钟校验三秒期限，并继续执行原有的占用、急停和维护检查。只有更高版本的租约能延长尚未到期的回位，旧观察与墙上时钟修正都不能续期。控制台服务与设备需要同步时钟。

相机墙每页最多十二路，以每秒三帧播放有时长上限的 MJPEG 流。重连会重新核验会话与当前 Node UID。验收应确认断网后不会继续续期，同名替换节点不会收到旧动作或展示旧视频。

```bash
go -C apps/rlark test ./astribot/authorization ./astribot/iam ./astribot/stationops
```

## 组件与文件

| 组件 | 位置 |
| --- | --- |
| IAM 服务（Go） | `apps/rlark/astribot/iam/`，入口 `apps/rlark/astribot/cmd/astribot-iam` |
| 门户守卫与控制台页面 | `apps/rlark-ui/src/astribot/iam/`（`portal.ts`；管理员控制台的「身份与访问」页，`/admin/iam`） |
| 登录页 | `apps/rlark-ui/src/astribot/sign-in/`（`build.mjs` 把它做成控制台镜像里的单个文件 `login.html`） |
| 发布接线 | `astribot/release/rlark.Dockerfile`（IAM 是它的镜像里的一个程序）、`astribot/release/rlark-ui.Dockerfile`、`astribot/release/images`、`astribot/release/control-plane/rlark.compose.yaml`、`astribot/release/rlark-ui.nginx.conf` 和同目录的 `rlark-ui.*.nginx.conf` |
| 服务账号供给 | `astribot/release/iam-provision.sh`（通过 Kubernetes 写入 service account Secret 哈希，不调用原生登录；明文 token 只写进 `${R}/iam/upstream-tokens.json`，0600） |

compose 里 `astribot-iam` 只在内部网络监听 8081，不发布宿主端口；`rlark-ui` 通过 `ASTRIBOT_IAM_URL` 转发。服务的镜像取 `ASTRIBOT_IAM_IMAGE`，由发布写进 env 文件；缺了它 compose 拒绝整个文件。网关的 `19000` 端口保持原样（Fleet 依赖），后续如需收敛用网络策略限制来源。

Gateway 只在管理命名空间的 `rlark-service-account-<name>` Secret 的 `data.token-sha256` 中保存 SHA-256 十六进制摘要；Bearer token 格式为 `rlsa.<name>.<random>`，明文只存在于权限为 0600 的 IAM token 文件中。
当 Gateway 的 `--kube-namespace` 不是 `default` 时，将 `RLARK_MANAGEMENT_NAMESPACE` 设为相同命名空间；供给脚本必须写入 Gateway 使用的命名空间。

## 首次部署

应用记录任务提交人的发布前，在管理机执行 `sudo env R=/home/cailiang/.local/share/rlark-runtime astribot/release/iam-provision.sh --submission-keys-only`。可重复执行，它会复用已有密钥对。将 `${R}/iam/submission-private.pem`（权限 0600）与 IAM 上游凭据一起备份。Gateway 只挂载 `submission-public.pem`。

创建任务或工作流时，IAM 用短时签名声明传递用户 ID 和用户名。Gateway 验证签名、有效期、路由和服务账号后，记录 `rlark.io/submitted-by` 和 `rlark.io/submitter-id`，资源编辑时保留这两项注解。混合版本发布期间，共享账号未携带声明时仍能提交任务，该任务缺少个人记录。协调更新 Gateway、Controller Manager、IAM 和控制台后，验证两个不同用户以及工作流生成的任务都显示预期提交人。

1. 正常走发布（`astribot/release/build.sh` + `rlarkctl release apply`）。apply 的 console 阶段会按顺序启动 `astribot-iam`、`rlark-ui`；首次启动自动建表（`astribot_iam_users/sessions/audit/schema_migrations`，advisory lock 保护）并引导两个默认账号。
2. 在管理机上以 root 供给上游 service account（脚本直接写入管理命名空间里的 Secret 哈希，不使用原生登录；传入 `--rotate-upstream-tokens` 可轮换）：

   ```bash
   sudo env R=/home/cailiang/.local/share/rlark-runtime \
     astribot/release/iam-provision.sh
   ```

3. 供给后重启一次 IAM 让它读到 token 文件，并连带重启控制台（nginx 启动时才解析地址）：

   ```bash
   sudo docker compose -p rlark -f /var/lib/rlark/rlark.compose.yaml \
     --env-file /var/lib/rlark/control-plane.env up -d --no-deps astribot-iam rlark-ui
   ```

4. 在管理机上验证：没有会话时页面被送往登录页，登录接口有应答。

   ```bash
   curl -s -o /dev/null -D - http://127.0.0.1/ | grep -iE '^(HTTP|location)'   # 302，Location: /login?next=/
   curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1/api/v1/auth/login   # 401，来自 IAM
   ```

   服务自己的 `/healthz` 只在容器网络内可达（`docker exec rlark-ui wget -qO- http://astribot-iam:8081/healthz`）。然后浏览器打开 `http://<控制面>/`：登录页；「身份与访问」（`/admin/iam`）属于管理员，用 `admin / astribot` 登录。

## 默认账号与首次改密

| 账号 | 初始密码 | 角色 |
| --- | --- | --- |
| `admin` | `astribot` | admin |
| `user` | `123` | operator |

两个默认密码都是弱口令：首次登录后立即在 **个人资料 → 修改密码** 改掉（新密码至少 8 位）。管理员重置他人密码不需要旧密码，重置会撤销目标用户的全部会话。

## 日常操作

Astribot 定制控制台的侧栏在浅色和深色主题下均展示 Astribot 与 RLark 标志。紧凑侧栏显示 Astribot 图标。

- **用户/角色**：管理员在「身份与访问 → 用户」管理账号。默认可分配管理员、操作员和只读用户。配置场站签名密钥后可分配机器人操作员。灰度期间，只有指定账号能以该角色登录。关闭角色时，已有分配仍保存在 PostgreSQL 中。
- 请使用同一兼容发布中的控制台、IAM 和 Gateway。升级期间，用户列表遇到无法识别的账号角色会显示「未知角色」，仍可查看其他账号。
- `rlark-ui` 镜像构建会检查管理员和机器人操作员两个入口页面引用的 JavaScript 与 CSS 文件是否都存在于镜像中。入口资源缺失时，构建会在镜像发布前失败。
- **新建用户**会在控制台顶栏上方打开侧边面板。点击关闭按钮或「取消」，或按 Esc，可返回用户列表。
- 使用用户列表上方的「角色」和「状态」下拉框筛选账号。浅色和深色主题下，下拉框右侧都显示向下箭头。
- **审计**：「审计」页记录登录成败、登出、用户增删改、重置密码、改密、授权拒绝；按操作者/动作/结果/时间过滤。
- **会话**：会话有效期 7 天；改密、重置、停用、撤销都会立即失效相关会话。已建立的 WebSocket 终端不受影响，随下一次握手失效。
- **单独滚动 IAM、登录页或门户守卫**：`astribot-iam` 是 `astribot/release/rlark.Dockerfile` 所建镜像里的一个程序，控制台镜像由 `astribot/release/rlark-ui.Dockerfile` 构建。先跑测试（`go -C apps/rlark test ./astribot/authorization ./astribot/iam`），构建镜像时不跑。把镜像按摘要发布到控制面的拉取仓库，只写进发布的 `images` 里 `astribot-iam` 或 `rlark-ui` 这一项（同一镜像里的其他程序仍用原来的镜像），再执行 `rlarkctl release apply`：console 阶段先重建 `astribot-iam`，再重建 `rlark-ui`（nginx 启动时才解析地址）。滚动 IAM 不会让任何人掉线：会话存在 PostgreSQL 里。
- **上游 token 轮换**：执行 `iam-provision.sh --rotate-upstream-tokens`，脚本会先更新 service account Secret 中的 SHA-256 哈希，再原子替换 token 文件。重启 `astribot-iam` 使其读取新凭据。IAM 只存哈希不存明文的只有它自己的会话；上游 token 文件是唯一明文落盘点，备份与权限按 0600 管理。
- **主机重启后恢复控制台**：如果首页返回 500 且 `/api/iam/session` 返回 502，先确认 IAM 和网关已运行，再执行 `docker restart rlark-ui`，让 nginx 重新解析当前容器地址。无会话 cookie 时，首页应跳转到 `/login`，会话接口应返回 401。

- **数据库回滚错误**。如果 IAM 启动时报 `roll back IAM transaction`，启动输出会同时保留迁移失败和 PostgreSQL 回滚失败的原因。

## 备份与恢复

控制面 PostgreSQL 的常规备份自动覆盖 `astribot_iam_*` 三张表；恢复数据库即恢复全部账号与会话（会话按 `expires_at` 自然过期）。`${R}/iam/upstream-tokens.json` 不在数据库里，需要单独纳入备份或按上文轮换。

## 回滚

`rlarkctl release apply --back` 按阶段逆序回退，`astribot-iam` 与 `rlark-ui` 一起回到上一版；`astribot_iam_*` 表保留不删。回退到方案 B 之前的版本可能重新启用 Gateway 原生登录，因此发布版本应保持在预期的 IAM-only 边界内。

## 已知限制

- 所有人类账号由 IAM 管理，Astribot 发布版无法访问原生登录页。
- 管理员可打开管理后台。操作员和只读用户访问后台地址时返回 `/`。
- `/internal/authorize` 信任能连接到 IAM 容器网络的调用方。在该网络持有有效会话即可取得对应角色的上游 token，因此 IAM 不能发布宿主端口。
- 退出时若 IAM 未确认撤销，浏览器仅停用本次退出的会话。服务端凭据可能仍有效，直至撤销或过期。延迟返回的退出请求和打开 `/login` 都不会影响之后建立的会话。
- IAM 不可用时，控制台的页面和业务调用由 nginx 应答 5xx；登录页是静态页仍能打开，但 IAM 恢复前登录会失败。
- IAM 不改变 RLark 的租户/资源归属模型；同角色用户看到的业务资源范围与原生一致。
- 授权的服务账号可通过 19000 端口调用 Gateway 机器接口。
- 不接 SSO/OIDC；登录失败按「账号+IP」退避（5 次锁 30 秒）。

场站详情在公网通过管理员 IAM 鉴权读取节点路径下的 hardware-summary 和 hardware-history。仅允许 GET 和固定历史查询，访客场站权限不变。
