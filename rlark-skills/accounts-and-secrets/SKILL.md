---
name: accounts-and-secrets
description: 用 rlarkctl 管理控制台用户和会话、审计、服务账号、任务密钥、SSH 公钥、agent 证书、租户。含秘密处理规则。
---

# 账号和密钥

先读 [rlarkctl-basics](../rlarkctl-basics/SKILL.md)。**Claude 不输入、不读取密码和令牌**：需要秘密的步骤请用户在自己的终端做，或由用户准备 0600 的文件。

## 用户（管理员，控制台地址）

```bash
rlarkctl user me
rlarkctl user list
rlarkctl user create --username <名> --display-name '<显示名>' --role viewer     # admin|operator|viewer，密码在终端输入
rlarkctl user update --select username=<名> --display-name '<显示名>' --role operator
rlarkctl user disable <名>
rlarkctl user enable <名>
rlarkctl user reset-password --select username=<名>
rlarkctl user delete --select username=<名>
rlarkctl user password                               # 改自己的，改完重新登录
rlarkctl user sessions
rlarkctl user revoke-others
rlarkctl user audit --actor <名> --limit 50
```

## 服务账号（程序用）

```bash
rlarkctl serviceaccount list
rlarkctl serviceaccount create --name <名> --role operator --out token.json
rlarkctl serviceaccount rotate <名> --out token-new.json   # 旧令牌立刻失效；--out 的文件不能已存在，建不了就不发请求
rlarkctl serviceaccount delete <名>
```

服务账号令牌只有 Gateway 直连认；要投递到集群用 `--deliver '{"clusters":["a"],"secret_name":"n"}'`；同名的任务密钥会被替换。

## 任务密钥、公钥、证书、租户

```bash
rlarkctl secret list                                 # 没有值
rlarkctl secret create -f secret.yaml                # {name,description,clusters,data}，文件 0600、用完删
rlarkctl secret update <名> -f secret.yaml           # clusters 是全部集群；不写 data 就保留原值
rlarkctl secret delete <名>
rlarkctl sshkey list --user <用户>
rlarkctl sshkey add <用户> --public-key "$(cat ~/.ssh/id_ed25519.pub)"
rlarkctl sshkey delete <用户> ~/.ssh/id_ed25519.pub  # 按内容找，不按会移位的序号
rlarkctl certificate list
rlarkctl certificate sign <集群> --out agent.json    # 替换存着的证书
rlarkctl certificate revoke --cert-type x509 --serial-number <序列号> --subject-key-id <id> --reason '…'
rlarkctl tenant list
rlarkctl tenant me
```
