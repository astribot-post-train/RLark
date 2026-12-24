package stationidentity

// What a wait for a new node's peers says to an operator, in the console's language.
const (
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
