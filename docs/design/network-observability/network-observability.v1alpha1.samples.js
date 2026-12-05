'use strict'
/*
 * RLark 网络观测 · M0 联调样例 · network-observability/v1alpha1
 *
 * 模拟数据，仅用于原型与前后端联调，不代表真实读数。
 * 字段与 m0-contract.md 保持同一语义：
 *   NodeRef        { name, uid, clusterId }
 *   Path           { pathId, source, destination, transport, probeConfigured,
 *                    businessExpected, health, probe, business }
 *   PathHealth     { sourceOnline, destinationOnline, probeState, reason }
 *   ProbeSample    { windowStart, windowEnd, lastUpdatedAt, state, settledCount,
 *                    timeoutCount, successCount, rttP50Ms, rttP95Ms }
 *   BusinessSample { windowStart, windowEnd, lastUpdatedAt, state, upBps, downBps }
 *
 * 最小样例覆盖：双向 SSH、集群内直连、仅业务、仅诊断、业务零值与探测过期并存、
 * 采集不可用、旧 Agent、源/对端离线、从未测量、排队、样本不足。
 * stress(now) 生成 50 节点 / 200 条有向路径，用于集群聚合与下钻压测。
 *
 * 时间均为 RFC 3339 UTC。所有构建函数接受 nowMs，便于原型按打开时刻生成年龄。
 */
window.NETWORK_OBS_V1ALPHA1 = (function () {
  const VERSION = 'network-observability/v1alpha1'
  const SOURCE = 'simulated'
  const CLUSTERS = [
    { id: 'hz', label: '华东 · 杭州' },
    { id: 'sz', label: '华南 · 深圳' },
    { id: 'bj', label: '华北 · 北京' }
  ]
  const NODES = [
    { name: 'hz-01', uid: 'uid-node-hz-01-7e31', clusterId: 'hz' },
    { name: 'hz-02', uid: 'uid-node-hz-02-512d', clusterId: 'hz' },
    { name: 'sz-01', uid: 'uid-node-sz-01-3c9a', clusterId: 'sz' },
    { name: 'sz-02', uid: 'uid-node-sz-02-6b04', clusterId: 'sz' },
    { name: 'bj-01', uid: 'uid-node-bj-01-2f8e', clusterId: 'bj' },
    { name: 'bj-02', uid: 'uid-node-bj-02-9a17', clusterId: 'bj' }
  ]
  const PROBE_WINDOW = 300
  const BUSINESS_WINDOW = 10

  const iso = ms => new Date(ms).toISOString()

  function build(nowMs) {
    const freshProbe = (settled, timeout, p50, p95) => ({
      windowStart: iso(nowMs - PROBE_WINDOW * 1000),
      windowEnd: iso(nowMs),
      lastUpdatedAt: iso(nowMs),
      state: 'fresh',
      settledCount: settled,
      timeoutCount: timeout,
      successCount: settled - timeout,
      rttP50Ms: p50 == null ? null : p50,
      rttP95Ms: p95 == null ? null : p95
    })
    const staleProbe = (ageSec, settled, timeout, p50, p95) => ({
      windowStart: iso(nowMs - (ageSec + PROBE_WINDOW) * 1000),
      windowEnd: iso(nowMs - ageSec * 1000),
      lastUpdatedAt: iso(nowMs - ageSec * 1000),
      state: 'stale',
      settledCount: settled,
      timeoutCount: timeout,
      successCount: settled - timeout,
      rttP50Ms: p50 == null ? null : p50,
      rttP95Ms: p95 == null ? null : p95
    })
    const emptyProbe = state => ({
      windowStart: null,
      windowEnd: null,
      lastUpdatedAt: state === 'unavailable' ? iso(nowMs - 20 * 1000) : null,
      state,
      settledCount: 0,
      timeoutCount: 0,
      successCount: 0,
      rttP50Ms: null,
      rttP95Ms: null
    })
    const freshBusiness = (upBps, downBps) => ({
      windowStart: iso(nowMs - BUSINESS_WINDOW * 1000),
      windowEnd: iso(nowMs),
      lastUpdatedAt: iso(nowMs),
      state: 'fresh',
      upBps,
      downBps
    })
    const staleBusiness = (ageSec, upBps, downBps) => ({
      windowStart: iso(nowMs - (ageSec + BUSINESS_WINDOW) * 1000),
      windowEnd: iso(nowMs - ageSec * 1000),
      lastUpdatedAt: iso(nowMs - ageSec * 1000),
      state: 'stale',
      upBps,
      downBps
    })
    const emptyBusiness = state => ({
      windowStart: null,
      windowEnd: null,
      lastUpdatedAt: state === 'unavailable' ? iso(nowMs - 15 * 1000) : null,
      state,
      upBps: null,
      downBps: null
    })
    const path = o => ({
      pathId: o.pathId,
      source: o.source,
      destination: o.destination,
      transport: o.transport,
      probeConfigured: o.probeConfigured !== false,
      businessExpected: o.businessExpected !== false,
      health: {
        sourceOnline: o.sourceOnline === false ? false : (o.sourceOnline === null ? null : true),
        destinationOnline: o.destinationOnline === false ? false : (o.destinationOnline === null ? null : true),
        probeState: o.probeState,
        reason: o.reason == null ? null : o.reason
      },
      probe: o.probe,
      business: o.business
    })

    const paths = [
      // 双向 SSH：两方向独立路径，均健康、新鲜。
      path({
        pathId: 'p-hz01-sz01-ssh', source: 'hz-01', destination: 'sz-01', transport: 'ssh_relay',
        probeState: 'healthy', probe: freshProbe(30, 0, 110, 148), business: freshBusiness(18_400_000, 7_900_000)
      }),
      path({
        pathId: 'p-sz01-hz01-ssh', source: 'sz-01', destination: 'hz-01', transport: 'ssh_relay',
        probeState: 'healthy', probe: freshProbe(30, 0, 30, 38), business: freshBusiness(24_200_000, 11_800_000)
      }),
      // 集群内直连。
      path({
        pathId: 'p-hz01-hz02-direct', source: 'hz-01', destination: 'hz-02', transport: 'direct_tcp',
        probeState: 'healthy', probe: freshProbe(45, 0, 2.8, 4.3), business: freshBusiness(92_100_000, 41_300_000)
      }),
      path({
        pathId: 'p-sz01-sz02-direct', source: 'sz-01', destination: 'sz-02', transport: 'direct_tcp',
        probeState: 'healthy', probe: freshProbe(12, 0, 1.8, 3.1), business: freshBusiness(12_800_000, 4_100_000)
      }),
      // 探测超时（新鲜），业务完整窗口为零值：零值与超时并存。
      path({
        pathId: 'p-bj01-sz02-ssh', source: 'bj-01', destination: 'sz-02', transport: 'ssh_relay',
        probeState: 'timeout', probe: freshProbe(6, 6, null, null), business: freshBusiness(0, 0)
      }),
      // 业务零值与探测过期并存：探测最后已知，业务新鲜且为完整窗口零值。
      path({
        pathId: 'p-bj01-bj02-direct', source: 'bj-01', destination: 'bj-02', transport: 'direct_tcp',
        probeState: 'unknown', probe: staleProbe(95, 30, 0, 1.8, 4.3), business: freshBusiness(0, 0)
      }),
      // 仅业务：未配置诊断探测。
      path({
        pathId: 'p-hz02-sz02-ssh', source: 'hz-02', destination: 'sz-02', transport: 'ssh_relay',
        probeConfigured: false, probeState: 'unconfigured', probe: emptyProbe('missing'),
        business: freshBusiness(6_200_000, 2_800_000)
      }),
      // 仅诊断：未预期业务采集。
      path({
        pathId: 'p-sz02-sz01-direct', source: 'sz-02', destination: 'sz-01', transport: 'direct_tcp',
        businessExpected: false, probeState: 'healthy', probe: freshProbe(9, 0, 1.9, 3.4),
        business: emptyBusiness('missing')
      }),
      // 采集端不可用：探测健康，业务读数为空。
      path({
        pathId: 'p-hz02-hz01-direct', source: 'hz-02', destination: 'hz-01', transport: 'direct_tcp',
        probeState: 'healthy', probe: freshProbe(30, 0, 2.1, 3.6),
        business: emptyBusiness('unavailable'), reason: 'collector_unavailable'
      }),
      // 旧 Agent：能力不支持，节点在线。
      path({
        pathId: 'p-bj02-bj01-direct', source: 'bj-02', destination: 'bj-01', transport: 'direct_tcp',
        probeState: 'unsupported', reason: 'old_agent', probe: emptyProbe('unsupported'),
        business: emptyBusiness('unsupported')
      }),
      // 源端节点离线：保留最后读数与时间戳。
      path({
        pathId: 'p-sz02-hz02-ssh', source: 'sz-02', destination: 'hz-02', transport: 'ssh_relay',
        sourceOnline: false, probeState: 'unknown', reason: 'node_heartbeat_missing',
        probe: staleProbe(180, 30, 3, 33, 41), business: staleBusiness(180, 9_400_000, 3_200_000)
      }),
      // 从未测量。
      path({
        pathId: 'p-hz02-bj02-ssh', source: 'hz-02', destination: 'bj-02', transport: 'ssh_relay',
        probeState: 'unknown', probe: emptyProbe('missing'), business: emptyBusiness('missing')
      }),
      // 已配置、等待调度。
      path({
        pathId: 'p-bj01-hz01-ssh', source: 'bj-01', destination: 'hz-01', transport: 'ssh_relay',
        probeState: 'queued', probe: emptyProbe('missing'), business: emptyBusiness('missing')
      }),
      // 对端节点离线：保留最后读数。
      path({
        pathId: 'p-hz01-bj02-ssh', source: 'hz-01', destination: 'bj-02', transport: 'ssh_relay',
        destinationOnline: false, probeState: 'unknown', reason: 'node_heartbeat_missing',
        probe: staleProbe(240, 30, 1, 28, 36), business: staleBusiness(240, 7_100_000, 2_400_000)
      }),
      // 成功样本不足：分位数为空，缺失率仍可计算。
      path({
        pathId: 'p-sz02-hz01-ssh', source: 'sz-02', destination: 'hz-01', transport: 'ssh_relay',
        probeState: 'insufficient_samples', reason: 'insufficient_samples',
        probe: freshProbe(3, 1, null, null), business: freshBusiness(3_100_000, 1_200_000)
      }),
      // 业务过期与探测新鲜独立：业务保留最后已知，探测正常。
      path({
        pathId: 'p-bj02-hz01-ssh', source: 'bj-02', destination: 'hz-01', transport: 'ssh_relay',
        probeState: 'healthy', probe: freshProbe(30, 0, 34, 46), business: staleBusiness(90, 4_600_000, 1_900_000)
      }),
      // 降级：连续超时比例高于阈值。
      path({
        pathId: 'p-bj02-sz01-ssh', source: 'bj-02', destination: 'sz-01', transport: 'ssh_relay',
        probeState: 'degraded', probe: freshProbe(30, 2, 110, 148), business: freshBusiness(2_400_000, 900_000)
      })
    ]

    return {
      version: VERSION,
      dataset: 'm0',
      label: 'M0 联调样例',
      source: SOURCE,
      clusters: CLUSTERS,
      nodes: NODES,
      paths
    }
  }

  // 确定性伪随机，保证同一版本每次生成同一组 50 节点 / 200 路径。
  function mulberry32(seed) {
    return function () {
      seed |= 0
      seed = (seed + 0x6d2b79f5) | 0
      let t = Math.imul(seed ^ (seed >>> 15), 1 | seed)
      t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296
    }
  }

  function stress(nowMs) {
    const rand = mulberry32(20261201)
    const iso = ms => new Date(ms).toISOString()
    const sizes = [{ id: 'hz', n: 18 }, { id: 'sz', n: 17 }, { id: 'bj', n: 15 }]
    const nodes = []
    sizes.forEach(group => {
      for (let i = 1; i <= group.n; i++) {
        const seq = String(i).padStart(2, '0')
        nodes.push({ name: group.id + '-' + seq, uid: 'uid-stress-' + group.id + '-' + i, clusterId: group.id })
      }
    })
    const clusterOf = name => nodes.find(n => n.name === name).clusterId
    const offlineSources = ['hz-14', 'sz-09']
    const offlineTargets = ['bj-06', 'sz-15']
    const taken = new Set()
    const paths = []
    let cursor = 0
    while (paths.length < 200 && cursor < 5000) {
      const source = nodes[cursor % nodes.length]
      let offset = (cursor * 37 + 11) % nodes.length
      let destination = nodes[offset]
      let guard = 0
      while (guard < nodes.length && (destination.name === source.name || taken.has(source.name + '>' + destination.name))) {
        offset = (offset + 1) % nodes.length
        destination = nodes[offset]
        guard++
      }
      if (destination.name === source.name) { cursor++; continue }
      const key = source.name + '>' + destination.name
      if (taken.has(key)) { cursor++; continue }
      taken.add(key)
      cursor++

      const clusterA = clusterOf(source.name)
      const clusterB = clusterOf(destination.name)
      const transport = clusterA === clusterB ? 'direct_tcp' : 'ssh_relay'
      const sourceOffline = offlineSources.includes(source.name)
      const targetOffline = offlineTargets.includes(destination.name)
      const roll = rand()

      // 离线节点保留已配置的探测最后读数；其余路径按配置概率抽样。
      const probeConfigured = (sourceOffline || targetOffline) ? true : rand() < 0.9
      const businessExpected = rand() < 0.88 || !probeConfigured
      const base = transport === 'direct_tcp' ? 2 + rand() * 6 : 22 + rand() * 260
      const settled = 6 + Math.floor(rand() * 25)
      const zeroWindow = rand() < 0.2
      const businessUp = zeroWindow ? 0 : 400_000 + Math.floor(rand() * 90_000_000)
      const businessDown = zeroWindow ? 0 : 150_000 + Math.floor(rand() * 40_000_000)
      const probeAge = Math.floor(rand() * 5) * 1000
      const businessAge = Math.floor(rand() * 4) * 1000
      const staleAge = 35 + Math.floor(rand() * 240)
      const staleBusinessAge = 35 + Math.floor(rand() * 240)

      let probeState
      let probe
      let business

      if (sourceOffline || targetOffline) {
        probeState = 'unknown'
        const lastSettled = 30
        const lastTimeout = Math.floor(rand() * 3)
        probe = {
          windowStart: iso(nowMs - (staleAge + 300) * 1000), windowEnd: iso(nowMs - staleAge * 1000),
          lastUpdatedAt: iso(nowMs - staleAge * 1000), state: 'stale', settledCount: lastSettled,
          timeoutCount: lastTimeout, successCount: lastSettled - lastTimeout,
          rttP50Ms: Number((base * 0.8).toFixed(1)), rttP95Ms: Number(base.toFixed(1))
        }
        business = {
          windowStart: iso(nowMs - (staleBusinessAge + 10) * 1000), windowEnd: iso(nowMs - staleBusinessAge * 1000),
          lastUpdatedAt: iso(nowMs - staleBusinessAge * 1000), state: 'stale',
          upBps: businessUp, downBps: businessDown
        }
      } else if (roll < 0.7) {
        probeState = 'healthy'
        probe = {
          windowStart: iso(nowMs - 300 * 1000), windowEnd: iso(nowMs - probeAge), lastUpdatedAt: iso(nowMs - probeAge),
          state: 'fresh', settledCount: settled, timeoutCount: 0, successCount: settled,
          rttP50Ms: Number((base * 0.78).toFixed(1)), rttP95Ms: Number(base.toFixed(1))
        }
      } else if (roll < 0.78) {
        probeState = 'degraded'
        probe = {
          windowStart: iso(nowMs - 300 * 1000), windowEnd: iso(nowMs - probeAge), lastUpdatedAt: iso(nowMs - probeAge),
          state: 'fresh', settledCount: settled, timeoutCount: Math.max(1, Math.floor(settled * 0.08)),
          successCount: settled - Math.max(1, Math.floor(settled * 0.08)),
          rttP50Ms: Number((base * 0.78).toFixed(1)), rttP95Ms: Number(base.toFixed(1))
        }
      } else if (roll < 0.85) {
        probeState = 'timeout'
        probe = {
          windowStart: iso(nowMs - 300 * 1000), windowEnd: iso(nowMs - probeAge), lastUpdatedAt: iso(nowMs - probeAge),
          state: 'fresh', settledCount: settled, timeoutCount: settled, successCount: 0,
          rttP50Ms: null, rttP95Ms: null
        }
      } else if (roll < 0.9) {
        probeState = 'unknown'
        probe = {
          windowStart: iso(nowMs - (staleAge + 300) * 1000), windowEnd: iso(nowMs - staleAge * 1000),
          lastUpdatedAt: iso(nowMs - staleAge * 1000), state: 'stale', settledCount: settled,
          timeoutCount: 0, successCount: settled,
          rttP50Ms: Number((base * 0.78).toFixed(1)), rttP95Ms: Number(base.toFixed(1))
        }
      } else if (roll < 0.94) {
        probeState = 'queued'
        probe = {
          windowStart: null, windowEnd: null, lastUpdatedAt: null, state: 'missing',
          settledCount: 0, timeoutCount: 0, successCount: 0, rttP50Ms: null, rttP95Ms: null
        }
      } else if (roll < 0.97) {
        probeState = 'unsupported'
        probe = {
          windowStart: null, windowEnd: null, lastUpdatedAt: null, state: 'unsupported',
          settledCount: 0, timeoutCount: 0, successCount: 0, rttP50Ms: null, rttP95Ms: null
        }
      } else {
        probeState = 'insufficient_samples'
        probe = {
          windowStart: iso(nowMs - 300 * 1000), windowEnd: iso(nowMs - probeAge), lastUpdatedAt: iso(nowMs - probeAge),
          state: 'fresh', settledCount: 3, timeoutCount: probeAge % 2, successCount: 3 - (probeAge % 2),
          rttP50Ms: null, rttP95Ms: null
        }
      }

      if (!probeConfigured) {
        probeState = 'unconfigured'
        probe = {
          windowStart: null, windowEnd: null, lastUpdatedAt: null, state: 'missing',
          settledCount: 0, timeoutCount: 0, successCount: 0, rttP50Ms: null, rttP95Ms: null
        }
      }

      if (!businessExpected) {
        business = {
          windowStart: null, windowEnd: null, lastUpdatedAt: null, state: 'missing', upBps: null, downBps: null
        }
      } else if (sourceOffline || targetOffline) {
        // 离线分支已保留业务最后已知读数与时间戳，这里不再覆盖。
      } else if (rand() < 0.1) {
        business = {
          windowStart: null, windowEnd: null, lastUpdatedAt: iso(nowMs - 15 * 1000), state: 'unavailable',
          upBps: null, downBps: null
        }
      } else if (rand() < 0.22) {
        business = {
          windowStart: iso(nowMs - (staleBusinessAge + 10) * 1000), windowEnd: iso(nowMs - staleBusinessAge * 1000),
          lastUpdatedAt: iso(nowMs - staleBusinessAge * 1000), state: 'stale',
          upBps: businessUp, downBps: businessDown
        }
      } else {
        business = {
          windowStart: iso(nowMs - 10 * 1000), windowEnd: iso(nowMs - businessAge), lastUpdatedAt: iso(nowMs - businessAge),
          state: 'fresh', upBps: businessUp, downBps: businessDown
        }
      }

      paths.push({
        pathId: 'sp-' + String(paths.length + 1).padStart(3, '0'),
        source: source.name,
        destination: destination.name,
        transport,
        probeConfigured,
        businessExpected,
        health: {
          sourceOnline: sourceOffline ? false : true,
          destinationOnline: targetOffline ? false : true,
          probeState,
          reason: sourceOffline || targetOffline ? 'node_heartbeat_missing'
            : probeState === 'unsupported' ? 'old_agent'
              : probeState === 'insufficient_samples' ? 'insufficient_samples' : null
        },
        probe,
        business
      })
    }

    return {
      version: VERSION,
      dataset: 'stress',
      label: '压测样例 · 50 节点 / 200 有向路径',
      source: SOURCE,
      clusters: CLUSTERS,
      nodes,
      paths
    }
  }

  return { version: VERSION, source: SOURCE, clusters: CLUSTERS, nodes: NODES, m0: build, stress }
})()
