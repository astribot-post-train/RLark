---
name: images-and-storage
description: 用 rlarkctl 管理 RLark 的镜像仓库（浏览仓库、标签、摘要）和存储类，列、上传、下载、删除存储里的文件。
---

# 镜像仓库和存储

先读 [rlarkctl-basics](../rlarkctl-basics/SKILL.md)。

```bash
rlarkctl registry list
rlarkctl registry repositories <id>
rlarkctl registry tags <id> --repository <仓库>
rlarkctl registry tag-details <id> --repository <仓库>
rlarkctl registry manifest <id> --repository <仓库> --tag <标签>     # 摘要
rlarkctl registry create --name <名字> --registry <主机:端口> --username <用户> --mode Selected --clusters a,b
rlarkctl registry update <id> --name <名字> --registry <主机:端口> --mode All     # 没选中的集群失去拉取凭据
rlarkctl registry delete <id>
```

密码在终端输入或 `--password-file`；`registry update` 不给就保持原样。`registry password` 会记审计，Claude 不用。

## 存储类

```bash
rlarkctl storage list
rlarkctl storage providers
rlarkctl storage create -f class.yaml --access-key-secret-file <文件>
rlarkctl storage update <名字> -f class.yaml         # 整体替换，密钥留空就是不改；文件里的 name 不同就是改名
rlarkctl storage delete <名字>
```

## 文件

```bash
rlarkctl storage ls <存储> --prefix models/
rlarkctl storage upload <存储> ./a.bin ./b.bin --prefix models/     # 每个文件限 500 MB，大文件走挂载；同名的会被覆盖
rlarkctl storage download <存储> models/a.bin [./a.bin]
rlarkctl storage rm <存储> models/a.bin              # 找不回来
```

仓库按集群分、机制和删镜像：`astribot/docs/architecture.md`（存储、镜像仓库）、`astribot/docs/troubleshooting.md`。
