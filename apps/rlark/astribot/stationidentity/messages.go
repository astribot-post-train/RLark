package stationidentity

// What Station API tells an operator about a join, in the console's language. Log lines and the errors of the
// node-facing API stay in English.
const (
	msgSelfHealed       = "这台机器上次以 %s 入网没走完（同一个隧道公钥，从没成为节点）：那条入网记录已自动清掉，公钥和隧道地址归这次入网"
	msgMemberForbidden  = "%s被拒：集群 %s 缺 %s 权限（astribot/station/deploy/member-rbac.yaml）"
	msgMemberFailed     = "%s失败：集群 %s：%v"
	msgMemberUnreached  = "连不上集群 %s：%v"
	msgReadClusterInfo  = "读取集群信息（kube-public/cluster-info）"
	msgNoSingleCluster  = "集群 %s 的 kube-public/cluster-info 里没有唯一的集群"
	msgNoAPIAddress     = "集群 %s 的 kube-public/cluster-info 里没有 API 地址"
	msgNoCACertificate  = "集群 %s 的 kube-public/cluster-info 里没有 CA 证书"
	msgBadCACertificate = "集群 %s 的 CA 证书读不出：%v"
	msgCheckJoinToken   = "核对建入网令牌的权限"
	msgCreateJoinToken  = "建入网令牌"

	msgPeersKeyed     = "peer 拿到密钥 %d/%d"
	msgPeersWaiting   = "（等 %s）"
	msgPeersShaken    = "；握手：%s"
	msgPeersNotShaken = "；还没有握手"
	msgPeersSilent    = "；无报告：%s"
	msgKeyNotTaken    = "%s 在 %s 内没有取走新节点的文档（看它的 station-agent / station-gateway）：%s"
	msgNoHandshake    = "peer 已有密钥但没有握手：UDP %s 没到这台机器（安全组 / 转发）：%s"
	msgNoPeerAnswered = "peer 已有密钥但没有握手：这台机器拨的 UDP %s 没有回应（安全组 / 转发）：%s"
	msgNoPeerReported = "%s 内没有一个 peer 有新的报告，也没有握手：%s"
)
