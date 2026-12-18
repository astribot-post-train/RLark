---
name: network-and-joins
description: 用 rlarkctl 看站点网络、扫描站点、批量加入机器人、SSH 入网、发入网码、机型口令和命名、公网枢纽转发、入网排障。
---

# 站点网络和入网

先读 [rlarkctl-basics](../rlarkctl-basics/SKILL.md)。流程和排障：`astribot/docs/install-join.md`。

## 扫描和加入机器人

```bash
rlarkctl network scan <站点> --wait
rlarkctl network scan-status <站点>
rlarkctl machine list --site <站点>                  # PHASE、PROBLEM、接管状态
rlarkctl nodeclass access <机型>                     # 口令录了没有（看不到口令）
rlarkctl nodeclass set-access <机型>                 # 终端输入，或 --node-password-file
rlarkctl machine admit <机器>=336 <机器>=337 --cluster-id <集群>
rlarkctl machine list --select node_name=<节点>      # 等到 Joined，或看 PROBLEM
```

加入默认归厂商拿着；要给 RLark 用再 `robot takeover`。

## SSH 入网（服务器）

```bash
rlarkctl join create --cluster-id <集群> --address <IP> --user <用户> --node-name <节点> --wait
rlarkctl join list --cluster-id <集群>
rlarkctl join retry <集群>.<节点> --user <用户> --wait
rlarkctl join clear <集群>.<节点> --machine-gone true
```

## 入网码

```bash
rlarkctl admission issue --cluster-id <集群> --node-name <节点> --category Server --out code.json   # 已有的入网会被替换，旧码失效
rlarkctl admission list --cluster-id <集群>
rlarkctl admission reissue <节点> --cluster-id <集群> --out code-new.json
rlarkctl admission revoke <节点> --cluster-id <集群>
rlarkctl admission clear <节点> --cluster-id <集群> --wait     # 没走完的入网、过期入网码的记录清掉重来
rlarkctl machine withdraw <machine>                            # 撤回停住的批量入网或换手（控制台「清除记录」）
```

码只出现一次，在 `--out` 的文件里，交给在机器上执行的人。

## 站点网络

```bash
rlarkctl network get
rlarkctl network spec -o json
rlarkctl network discovery <站点> -d '{"enabled":true,"ranges":["10.0.0.0/24"],"intervalSeconds":60,"from":{"clusterID":"<集群>","nodeName":"<Hub>"}}'
rlarkctl network discovery <站点> --off
rlarkctl network relay <集群> <节点> on              # 公网枢纽转发
rlarkctl network set-spec -f spec.json               # 整段替换 nodes、names 或 sites
rlarkctl nodeclass naming <机型> --node-name '<模板>' --display-name '<模板>'
```

写都带读到的版本，中间被别人改过就 409：重读再做。
