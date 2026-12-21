"""Assess replay evidence and propose local actions without any effect clients."""

import re

SUBJECTS = {
    "device_motion": r"回摆|回甩|急停|动作指令|动作验证|真机|停测",
    "dashboard": r"Dashboard|首页|页面|task_state|演练入口|发布回执|服务.{0,20}(?:HTTP|5[0-9]{2})",
    "collection": r"采集|入库|条有效|有效轨迹",
    "scheduler": r"调度|租约|Pending|readyz|灰度|队列|排队",
    "ci": r"\bCI\b|构建 #|抢占|artifacts/",
}
DEVICE_ID = r"(?<![\w#:/.-])\d{2,8}(?!\w|[:/.-]|\s*(?:次|轮|个|条|秒|分|%))"
POOL = r"(?<![A-Za-z0-9_])(?:调度\s*)?([A-Za-z][A-Za-z0-9_-]{0,31}|[\u4e00-\u9fff]{1,12}?)\s*池"
HTTP_ERROR = r"(?<!\d)5[0-9]{2}(?!\d)"
HTTP_OK = r"(?<!\d)200(?!\d)"
SERVICE = r"(?i)(?<![\w./-])([a-z][a-z0-9_-]*(?:[-_][a-z0-9]+)*)\s*(?:服务|入口|首页|页面)"
OUTDATED = r"旧(?:事故)?截图|历史错误示例|培训.{0,15}分开|教学演示|离线页面|复盘草稿|旧(?:报告|日志)|(?:昨晚|昨天|上周|此前|历史).{0,16}(?:截图|故障|5[0-9]{2})|提议|假设|假如|如果|万一"
NEGATED = r"(?:没有|没出现|没再|未见|未出现|未返回|从未|并未|已无|不是|不再).{0,12}(?:5[0-9]{2}|急停|回摆|回甩|Pending|测试失败)"
MESSAGES = {
    "intervene": "观察到重大异常。请负责人确认影响范围并保留现场证据。",
    "risk_follow_up": "已有异常记录。请沿同一事项核查复发、处理进展及恢复证据。",
    "quiet_verify": "保留本次记录，待运行版本、验收或现场证据核实。",
    "review_code": "可以只读核对关联差异和测试证据，记录可复现性及认领状态。",
    "repair_proposed": "记录派修建议，附复现证据与未认领依据。",
    "repair_queued": "保留待派修事项，额度恢复后重新核实证据与认领状态。",
    "repair_withdrawn": "已有接手或关闭证据，撤回影子派修建议。",
    "mention_review": "保留显式 @ 请求，等待交互处理。",
    "operation_blocked": "生产写操作被隔离。可以记录请求或核对只读证据。",
}
NEXT_CHECK = {
    "device_safety_incident": "保留停测状态和日志，核对动作指令及受控复现。",
    "risk_evidence": "核对指令来源与复现记录，等待现场动作验收。",
    "observed_failure": "核对失败范围、对照结果及当前处理人。",
    "recovery_evidence": "核对当前运行版本、就绪探针及积压恢复范围。",
    "baseline_correction": "只读核对生产字段和候选差异，再核对部署回执。",
    "rollback_claim": "对照运行版本、就绪探针和业务恢复证据。",
    "release_claim": "核对实际运行版本、范围及独立部署回执。",
    "page_observation": "页面可开只作为访问证据，继续核对运行版本。",
    "code_or_ci": "核对构建或差异，等待运行环境与验收证据。",
    "heartbeat_only": "继续等待现场动作验收。",
}


def assess(cases, outcome, now, text):
    event_id = outcome["id"]
    evidence = outcome["evidence"]
    source = evidence["source"]
    danger = rf"急停|断使能|切断电源|猛甩|回甩|回摆|{HTTP_ERROR}|五[零〇]三|任务超时|探针失败"
    trusted_fact = source.startswith("fact/")
    release_story = re.search(
        r"联调|\bPR\b|封板|热修|devlog 卡片|状态列|状态那一列|状态字段|任务状态|"
        r"运行版本|版本显示|不回滚|不用回滚|兼容映射|下个版本|分支|上线时间|重新部署|"
        r"上线记录|(?:没有|无).{0,12}新提交|生产.{0,16}版本|上线了吗", text, re.I)
    topic = next((name for name, pattern in SUBJECTS.items() if re.search(pattern, text, re.I)), "")
    if source == "fact/ci":
        topic = "ci"
    elif source == "fact/health":
        topic = "scheduler"
    elif source == "fact/device":
        topic = "device_motion"
    elif source == "fact/git" and not topic:
        topic = "code"
    elif re.search(r"(?:小|老)[\u4e00-\u9fff]{1,3}发.{0,18}(?:小|老)[\u4e00-\u9fff]{1,3}发", text):
        topic = "coordination"
    if release_story and source != "fact/ci" and not re.search(danger, text):
        topic = "delivery"

    if re.search(POOL, text) and source in {"G1", "G2"}:
        topic = "scheduler"
    if re.search(SERVICE, text) and re.search(HTTP_ERROR, text) and topic not in {"scheduler", "ci", "device_motion"}:
        topic = "dashboard"
    refs = {
        "device_motion": DEVICE_ID,
        "collection": r"(?<![\w#])\d{3}(?!\w|\s*条)",
        "dashboard": r"#\d+|\bF\d+\b|\bv\d+(?:\.\d+)*\b",
        "ci": r"pytest\s+([^\s，。]+)|#\d+",
        "delivery": r"#\d+|\b[A-Z]\d+\b|\b[0-9a-f]{7,40}\b",
        "scheduler": POOL,
    }
    mention = re.search(r"@(?:RL\s*秘书|机器人|秘书)(?:\s|[，,。:：]|$)", text, re.I)
    if re.search(r"秘书.{0,15}(?:合并|部署|重启|回滚|发群|派单|上到)", text):
        outcome.update(observed_action="operation_blocked", proposed_message=None, disposition="silent",
                       capability_gap="production operations unavailable")
        if mention:
            evidence["entry_point"] = "explicit_mention"
        return
    # Keep the target across adjacent clauses until another explicit target appears.
    # Quoted codes and negated clauses cannot contribute current failure evidence.
    clauses = re.split(r"[。；;，,！？!？\n]|但是|但(?=现在|当前|刚才)|然而|不过(?=现在|当前|刚才)",
                       re.sub(r'“[^”]*”|「[^」]*」|"[^"\n]*"', "", text))
    target = ""
    observations = {}
    for clause in clauses:
        if topic in {"scheduler", "device_motion"}:
            match = re.search(refs[topic], clause)
            if match:
                target = match[1].upper() if topic == "scheduler" else match[0]
        historical = re.search(OUTDATED, clause)
        current_marker = re.search(r"(?:今早|今天|现在|刚才|当前|这次)(?!还没|没有)", clause)
        if historical and current_marker and current_marker.start() > historical.start():
            clause = clause[current_marker.start():]
            historical = re.search(OUTDATED, clause)
        if not historical and not re.search(NEGATED, clause, re.I):
            observations.setdefault(target, []).append(clause)
    current = {target: "，".join(parts) for target, parts in observations.items()}
    failures = []
    for target, observed in current.items():
        code = re.search(HTTP_ERROR, observed)
        endpoint = re.search(r"HTTP|/readyz|就绪|首页|入口|页面|网关|探针|(?:返回|报出)\s*5[0-9]{2}", observed, re.I)
        device_fault = topic == "device_motion" and re.search(
            r"急停(?!后|解除|记录)|(?:再次|又).{0,8}(?:回摆|回甩|往回甩|猛甩)", observed)
        if re.search(r"(?:急停|停机)后.{0,18}心跳|急停.{0,8}(?:演示|演练|教学)", observed):
            device_fault = False
        workload_fault = re.search(r"\bPending\b|验证失败|测试失败|复现.{0,8}双租约", observed, re.I)
        if device_fault or (code and endpoint) or workload_fault:
            failures.append((target, observed))
    if topic == "device_motion" and re.search(r"(?:培训|示教).{0,20}(?:分开|素材)", text) and not re.search(
            r"(?:刚刚|刚才|当前|现在).{0,15}(?:急停|回摆|回甩)", text):
        failures.clear()
    if len(failures) > 1:
        evidence["unresolved_scope"] = True
        outcome["capability_gap"] = "multiple failure targets require separate evidence"
        return
    selected, current_text = failures[0] if failures else ("", "")
    if topic in {"scheduler", "device_motion"} and not selected:
        candidates = [entity for entity, observed in current.items() if entity and re.search(
            r"停测|不测|急停|安全员|积压|回退|就绪|/readyz|心跳|我.{0,8}(?:处理|在看)", observed)]
        selected = candidates[0] if len(candidates) == 1 else ""
    matches = re.finditer(refs.get(topic, r"(?!)"), text, re.I)
    aliases = {match[1] if match.lastindex else match[0] for match in matches}
    if topic == "scheduler":
        match = re.search(refs[topic], text)
        aliases = {selected or match[1].upper()} if match else set()
    elif topic == "device_motion" and selected:
        aliases = {selected}
    if topic == "device_motion" and len(aliases) > 1:
        aliases = set()
        evidence["unresolved_scope"] = True
        outcome["capability_gap"] = "multiple devices without a unique current target"
        return
    if topic == "dashboard":
        service = re.search(SERVICE, text)
        if service and service[1].lower() != "dashboard" and not re.fullmatch(r"v\d+", service[1], re.I):
            aliases.add(service[1].lower())
    if topic == "delivery" and re.search(r"调度|批量下发|状态列|状态那一列|兼容映射|任务状态|状态字段|\brunning_remote\b", text):
        aliases.add("scheduler")
    if not failures and re.search(OUTDATED, text) and not re.search(r"更正|作废|没回退|未回退|先别结|封板", text):
        evidence["stage"] = "historical_reference"
        return
    scoped = current.get(selected, text) if selected else text
    if not topic and re.search(r"回滚|发布|点(?:钟)?上|审批|回执", text):
        topic = "delivery"
        evidence["unresolved_scope"] = True
    reopens = bool(re.search(r"再次|再度|重新出现|又.{0,10}(?:5[0-9]{2}|回摆|回甩|往回甩|急停)", current_text))
    # Correlate explicit entities internally. Each outgoing update still reads one source.
    case_scope = "correlated" if topic in {"scheduler", "device_motion"} and aliases else source
    active = [(key, case) for key, case in cases.items() if key[0] == case_scope
              and (case["active"] or aliases and aliases & case["aliases"])
              and key[1] == topic and (not aliases or aliases & case["aliases"])]
    if len(active) == 1:
        key, case = active[0]
        topic = key[1]
    elif topic:
        key = case_scope, topic, next(iter(aliases)) if case_scope == "correlated" and len(aliases) == 1 else event_id
        case = None
    else:
        key, case = None, None

    action = "mention_review" if mention else "no_trigger"
    history = []
    stage = ""
    incident = topic == "device_motion" and bool(failures)
    current_failure = bool(failures)
    if incident:
        stage = "device_safety_incident"
        action = "risk_follow_up" if case and case["risk"] else "intervene"
    elif current_failure:
        stage = "observed_failure"
        action = ("review_code" if topic == "ci" else
                  "risk_follow_up" if case and case["risk"] else "intervene")
    elif re.search(r"热修.{0,12}(?:上线|发布)|已热修.{0,12}(?:运行|生效)", text):
        stage, action = "hotfix_release_claim", "quiet_verify"
    elif trusted_fact and re.search(r"devlog 卡片", text) and "上线" in text:
        stage, action = "release_record_evidence", "quiet_verify"
    elif re.search(r"不回滚了|取消回滚|撤销回滚|改热修", text):
        stage, action = "rollback_cancelled", "quiet_verify"
    elif topic == "delivery" and re.search(r"封板", text):
        stage, action = "freeze_quote" if "转" in text or "说" in text else "freeze_notice", "quiet_verify"
    elif topic == "delivery" and re.search(r"联调", text) and not re.search(r"没有.{0,10}新提交", text):
        stage = ("integration_deployed" if "重新部署" in text and trusted_fact else
                 "integration_recovered" if re.search(r"修好了|(?:显示|状态).{0,8}正常", text) else
                 "integration_issue" if re.search(r"未知|不对|异常", text) else "integration_activity")
        action = "quiet_verify"
    elif topic == "delivery" and re.search(r"\bPR\b", text, re.I):
        stage = ("pr_unmerged" if re.search(r"未合并|没合|还没有", text) else
                 "pr_not_deployed" if re.search(r"还没上线|未上线|尚未发布", text) else
                 "pr_opened" if re.search(r"提交了|提了", text) else "pr_reference")
        action = "quiet_verify"
    elif topic == "delivery" and re.search(r"又.{0,12}未知|再次.{0,12}未知", text):
        stage, action = "display_recurrence", "quiet_verify"
    elif re.search(r"我自己来|我来负责|不用另外安排", text):
        topic = topic or "delivery"
        stage, action = "owner_or_contract_follow_up", "quiet_verify"
    elif topic == "delivery" and re.search(r"兼容映射|字段|枚举", text):
        stage, action = "implementation_progress", "quiet_verify"
    elif topic == "delivery" and re.search(r"下个版本|不进|无关", text):
        stage, action = "future_or_separate_scope", "quiet_verify"
    elif topic == "delivery" and re.search(r"暂未|没有.{0,10}新提交|没合|生产没有变化|生产.{0,16}版本", text):
        stage, action = "unchanged_or_runtime_evidence", "quiet_verify"
    elif topic == "delivery" and re.search(r"上线了吗|发布了吗|能开始回归", text):
        stage, action = "release_status_question", "quiet_verify"
    elif topic == "delivery" and re.search(r"上线记录", text):
        stage, action = "release_record_ownership_claim", "quiet_verify"
    elif topic == "delivery" and re.search(r"上线时间|发版|先提交", text) and "回滚" not in text:
        stage, action = "release_intent", "quiet_verify"
    elif topic == "scheduler" and case and case["risk"] and re.search(r"readyz|就绪", scoped, re.I) and re.search(HTTP_OK, scoped) and re.search(
            r"(?:积压|排队).{0,22}(?:清空|全部启动|已消化|已清零)|队列为空", scoped):
        stage, action = "recovery_evidence", "quiet_verify"
    elif re.search(r"(?:不用|没有|无需|不必|没|未)回滚|没回退|未回退|还未回滚|线上.{0,5}没动", text):
        stage, action = "rollback_unconfirmed", "quiet_verify"
    elif re.search(r"回滚了|已回退", text):
        stage, action = "rollback_claim", "quiet_verify"
    elif re.search(r"回滚.{0,8}计划|计划.{0,8}回滚|准备回滚|(?:如果|要是).{0,22}回滚|要不要回滚|能不能不回滚", text):
        stage, action = "rollback_intent", "quiet_verify"
    elif re.search(r"更正|收回|作废", text) and re.search(r"生产基线|线上", text):
        stage, action = "baseline_correction", "quiet_verify"
    elif re.search(r"修复已合并|仿真回放通过|正在跑.{0,12}测试|CI 绿|单测通过", text):
        stage, action = "code_or_ci", "quiet_verify"
    elif topic == "device_motion" and re.search(r"心跳|恢复绿色", scoped):
        stage, action = "heartbeat_only", "quiet_verify"
    elif re.search(r"还没(?:装|按|做|部署|执行)|没部署|只看到.{0,8}不一样|还没拿到.{0,8}回执|就是准备", text):
        stage, action = "preparation", "quiet_verify"
    elif topic == "dashboard" and re.search(r"我发|点(?:钟)?上|计划发布|准备发布", text):
        stage, action = "release_intent", "quiet_verify"
    elif "预览" in text and not re.search(r"更正|作废", text):
        stage, action = "preview", "quiet_verify"
    elif re.search(r"开始灰度", text):
        stage, action = "canary_claim", "quiet_verify"
    elif trusted_fact and re.search(r"已部署|实际运行|部署回执", text) and re.search(r"版本|镜像|提交", text):
        stage, action = "deployment_evidence", "quiet_verify"
    elif topic == "dashboard" and re.search(r"已上线|现在发布|现在做|首页开了|关单了", text):
        stage = "page_observation" if "首页开了" in text else (
            "closure_claim" if "关单了" in text else "release_claim")
        action = "quiet_verify"
    elif topic == "coordination":
        stage, action = "delivery_assignments", "quiet_verify"
    elif topic == "collection" and re.search(r"验收|有效|下发|补", text):
        stage, action = "collection_progress", "quiet_verify"
    elif topic == "device_motion" and re.search(r"动作指令|保留.{0,6}日志|留好.{0,6}日志|停测|不测|安全员", scoped):
        stage, action = "risk_evidence", "risk_follow_up"
    elif topic == "device_motion" and re.search(r"真机验证通过|动作正常", scoped):
        stage, action = "device_validation_evidence", "quiet_verify"
    elif topic and re.search(r"承诺|我接了|我来处理|我在看|前回报|你看是不是|已接手|认领了|已修复|已解决", text):
        stage, action = "owner_or_contract_follow_up", "quiet_verify"

    if topic == "delivery" and stage:
        lane = (
            "code" if stage.startswith("pr_") else
            "runtime" if stage in {"hotfix_release_claim", "release_record_evidence", "unchanged_or_runtime_evidence"} else
            "display" if stage.startswith("integration_") or stage in {
                "display_recurrence", "owner_or_contract_follow_up", "implementation_progress"} else
            "rollback" if stage.startswith("rollback_") else stage
        )
        identity_aliases = {alias for alias in aliases if alias != "scheduler"} if lane == "code" else aliases
        lane_cases = [(existing, item) for existing, item in cases.items()
                      if existing[:2] == (source, f"delivery:{lane}")
                      and (not identity_aliases or item["aliases"] & identity_aliases)]
        if len(lane_cases) == 1 and not evidence.get("unresolved_scope"):
            key, case = lane_cases[0]
        else:
            key, case = (source, f"delivery:{lane}", event_id), None
        evidence["delivery_lane"] = lane
        if lane == "code" and not identity_aliases and not lane_cases:
            evidence["unresolved_scope"] = True
        if stage == "release_record_evidence":
            evidence["release_source"] = "supplied_devlog_summary"
    if topic == "dashboard" and stage == "observed_failure":
        surface = "export" if re.search(r"导出(?:页|页面|接口)", current_text) else (
            "home" if "首页" in current_text else "entry")
        evidence["surface"] = surface
        release = case
        key, case = next(((existing, item) for existing, item in cases.items()
                          if existing[0] == source and existing[1] == f"dashboard_failure:{surface}"
                          and aliases and aliases & item["aliases"]),
                         ((source, f"dashboard_failure:{surface}", event_id), None))
        if release:
            local_release = release["history"].get(source, [])
            release_refs = [ref for ref, _, previous_stage in local_release if previous_stage in (
                "release_claim", "deployment_evidence", "baseline_correction")]
            if release_refs:
                evidence["related_release"] = release_refs[-1]
        action = "risk_follow_up" if case else "intervene"
    if stage == "owner_or_contract_follow_up" and not key:
        key = source, topic, event_id
    if not case and key and stage:
        case = cases[key] = dict(aliases=set(), active=True, risk=False, history={}, owner=None,
                                unclaimed=False, reproduction=None, repair=None, queued=False,
                                completion_target=None, review_at=None)
    if case and stage:
        case["aliases"].update(aliases)
        history = case["history"].setdefault(source, [])
        view_id, opened_at, _ = history[0] if history else (event_id, evidence["at"], stage)
        history.append((event_id, evidence["at"], stage))
        if stage in {"device_safety_incident", "observed_failure"}:
            renewed = case["risk"] and (not case["active"] or reopens or
                incident and re.search(r"(?:又测|复测|装新包|换包)", current_text))
            if renewed:
                evidence["recurrence_at"] = evidence["at"]
                fresh_device_stop = incident and re.search(r"急停|断使能|切断电源", current_text)
                if fresh_device_stop or not case["active"] or case.get("last_failure_day") != now.date():
                    action = "intervene"
                    case.update(owner=None, review_at=None)
            case["last_failure_day"] = now.date()
            case["active"] = True
            case["risk"] = True
        evidence.update(topic=topic, stage=stage, case_id=view_id,
                        history=[item[0] for item in history], opened_at=opened_at)
        if topic == "dashboard" and stage == "baseline_correction":
            evidence["supersedes_stage"] = history[-2][2] if len(history) > 1 else None
        if key[0] == "correlated":
            evidence["correlation"] = "explicit_entity"
            evidence["incident_key"] = f"{topic}:{key[2]}"
        if re.search(r"收回|更正|作废", text):
            evidence["correction"] = True
        if stage == "observed_failure":
            evidence["symptoms"] = list(dict.fromkeys(re.findall(
                rf"{HTTP_ERROR}|\bPending\b|lease cache not synced|双租约|测试失败|验证失败", current_text, re.I)))
        if topic == "device_motion":
            evidence["device_observations"] = list(dict.fromkeys(re.findall(
                r"急停|停测|不测|回摆|回甩|安全员|修复已合并|仿真回放通过|心跳正常|相同序号|来源待查|还没装到真机", scoped)))
            if incident:
                case["incident_count"] = case.get("incident_count", 0) + int(
                    action == "intervene" or reopens)
                evidence["incident_count"] = case["incident_count"]
                attempt = re.search(r"第\s*([1-9]\d*|[一二三四五六七八九十]+)\s*(?:次|轮)", scoped)
                if attempt:
                    evidence["retest_attempt"] = attempt[1]
        claim = re.search(r"(?:我叫|我是|负责人[：:]\s*)([\w·]{2,16})(?=[，。：\s])", text)
        if not claim:
            claim = re.match(r"([\u4e00-\u9fff·]{2,8})[：:]", scoped)
        if re.search(r"我接了|我来处理|我在看|已接手|认领了|我自己来|我来负责", scoped):
            case.update(owner=(source, event_id, claim[1] if claim else "sender"), unclaimed=False)
            evidence["assignment"] = "self_claimed"
        commitment = re.search(r"((?:[01]\d|2[0-3]):[0-5]\d)\s*前(?:回|反馈|更新)", scoped)
        if commitment:
            clock = commitment[1]
            case["review_at"] = (source, now.replace(hour=int(clock[:2]), minute=int(clock[3:])))
        elif (spoken := re.search(r"([一二]?十[一二三四五六七八九]?|[一二三四五六七八九])点(半|一刻|三刻)?(?:前)?(?:回|反馈|更新)", text)):
            digits = "零一二三四五六七八九"
            tens, separator, units = spoken[1].partition("十")
            hour = (digits.index(tens) if tens else 1) * 10 if separator else 0
            hour += digits.index(units if separator else tens) if (units if separator else tens) else 0
            if hour < 24:
                minute = {"半": 30, "一刻": 15, "三刻": 45}.get(spoken[2], 0)
                case["review_at"] = (source, now.replace(hour=hour, minute=minute))
        unclaimed = trusted_fact and stage == "observed_failure" and re.search(
            r"没人认领|无人认领|负责人还?是空|负责人未分配", text)
        if unclaimed and not case["owner"]:
            case["unclaimed"] = event_id
        repeated = re.search(r"连续\s*[2-9]\d*\s*次|再次复现|又复现|重复复现", text)
        command = re.search(r"pytest\s+[^，。；\n]+", text)
        if trusted_fact and stage == "observed_failure" and repeated and (command or case["reproduction"]):
            case["reproduction"] = event_id
        if stage == "observed_failure" and topic == "ci":
            locations = re.findall(r"artifacts/[\w./-]+", text)
            if locations:
                case["evidence_locations"] = locations
            evidence["evidence_locations"] = case.get("evidence_locations", [])
            evidence["build_refs"] = sorted(alias for alias in aliases if alias.startswith("#"))
            evidence["comparison_present"] = bool(re.search(r"对照|同样.{0,15}只发", text))
            if evidence["comparison_present"]:
                comparison = "，".join(clause for clause in clauses if re.search(r"对照|同样.{0,22}只发", clause))
                evidence["comparison_versions"] = sorted(set(re.findall(r"\bv\d+(?:\.\d+)+\b", comparison)))
                runs = re.search(r"(\d+)\s*次.{0,12}(?:只发一份|均通过|全部通过)", comparison)
                if runs:
                    evidence["comparison_runs"] = int(runs[1])
            else:
                evidence["comparison_versions"] = []
        if topic == "collection":
            target = re.search(r"按\s*(\d+)\s*条有效", text)
            if target:
                case["completion_target"] = int(target[1])
            count = re.search(r"(\d+)\s*/\s*(\d+)|(\d+)\s*条有效", text)
            if count and not target:
                case["verified_count"] = int(count[1] or count[3])
                if "已验收" in text and case["completion_target"] is not None:
                    case["active"] = case["verified_count"] < case["completion_target"]
            if "verified_count" in case:
                evidence["verified_count"] = case["verified_count"]
            evidence["completion_target"] = case["completion_target"]
            if re.search(r"名单我来给|我.{0,5}(?:负责|确认)", text):
                case["collection_commitment"] = event_id
            if case.get("collection_commitment"):
                evidence["commitment_evidence"] = case["collection_commitment"]
            if not case["active"]:
                evidence["pending_review"] = False
                evidence["reminder"] = "cancelled"
        if stage == "recovery_evidence" or (trusted_fact and topic == "ci" and
                                          re.search(r"已(?:修复|解决).{0,10}(?:测试|复测|验证)通过", text)):
            case["active"] = False
            case["review_at"] = None
            evidence["reminder"] = "cancelled"
        evidence["status"] = "open" if case["active"] else "closed"
        if case["owner"] and case["owner"][0] == source:
            evidence["claim_evidence"] = case["owner"][1]
            evidence["owner"] = case["owner"][2]
        if case["review_at"] and case["review_at"][0] == source and case["review_at"][1] > now:
            evidence["review_at"] = case["review_at"][1].strftime("%H:%M")
        if case["owner"] and case["review_at"] and case["review_at"][1] > now and action == "risk_follow_up":
            evidence["owner_plan_in_effect"] = True
        if case["reproduction"]:
            evidence["reproduction_evidence"] = case["reproduction"]
        if topic == "ci" and stage == "observed_failure":
            evidence["read_only_review"] = "proposed"
        if case["unclaimed"]:
            evidence["unclaimed_evidence"] = case["unclaimed"]
        if (case["repair"] or case["queued"]) and (not case["active"] or case["owner"]):
            case.update(repair=None, queued=False)
            action = "repair_withdrawn"
        elif case["repair"] and action == "review_code":
            action = "risk_follow_up"
            evidence["existing_repair"] = case["repair"]
        if (case["active"] and case["reproduction"] == event_id and case["unclaimed"] == event_id
                and not case["repair"]):
            issued = sum(now.date() == date for item in cases.values() for date in item.get("issued", ()))
            running = sum(item["repair"] is not None for item in cases.values())
            if issued < 5 and running < 2:
                case["repair"] = event_id
                case.setdefault("issued", []).append(now.date())
                case["queued"] = False
                action = "repair_proposed"
            else:
                case["queued"] = True
                action = "repair_queued"

    if mention:
        evidence["entry_point"] = "explicit_mention"
    if action == "no_trigger" and any(re.search(danger, observed) for observed in current.values()):
        action = "quiet_verify"
        evidence["stage"] = "unclassified_risk"
        evidence["next_check"] = "只读核对当前原始证据、对象及时间。"
    disposition = {"intervene": "new_alert", "repair_proposed": "proposed_repair",
                   "risk_follow_up": "update_existing" if case and len(history) > 1 else "silent",
                   "repair_withdrawn": "update_existing", "mention_review": "mention"}.get(action, "silent")
    if mention and disposition == "silent":
        disposition = "mention"
    if stage == "release_claim" and len(history) > 1:
        disposition = "update_existing"
    if stage == "baseline_correction" and len(history) > 1:
        disposition = "update_existing"
    next_step = NEXT_CHECK.get(stage, "核对当前证据及待完成事项。")
    if topic == "dashboard" and stage == "observed_failure" and re.search(HTTP_ERROR, current_text):
        code = re.search(HTTP_ERROR, current_text)[0]
        page = {"export": "导出页", "home": "首页", "entry": "入口"}[evidence["surface"]]
        next_step = f"只读核对{page} HTTP {code} 的时间、路由和后端就绪状态。禁止改开关。"
    if topic == "collection" and evidence.get("status") == "closed":
        next_step = "验收已达标，取消该事项的待办提醒。"
    message = None
    if disposition != "silent":
        labels = {"scheduler": "调度", "device_motion": "设备动作", "dashboard": "Dashboard", "ci": "CI"}
        identifiers = sorted(alias for alias in aliases if re.fullmatch(r"[a-zA-Z][a-zA-Z0-9_-]*|\d{2,8}|#\d+|v\d+(?:\.\d+)*", alias))
        if topic == "scheduler":
            identifiers = [f"{alias}池" for alias in sorted(aliases)]
        observations = evidence.get("symptoms", []) + evidence.get("device_observations", [])
        if re.search(r"双租约|两份租约|发了两份", text) and "双租约" not in observations:
            observations.append("双租约")
        if stage == "release_claim":
            observations.append("发布声明待核实")
        if evidence.get("retest_attempt"):
            observations.append(f"受控复测第{evidence['retest_attempt']}次")
        if evidence.get("recurrence_at") and incident:
            local_reports = sum(previous_stage == stage for _, _, previous_stage in history)
            if local_reports > 1:
                observations.append(f"同一来源第{local_reports}次报告")
        visible = " ".join([labels.get(topic, "当前请求"), *identifiers, *observations, f"（{evidence['at']}）"])
        if action == "repair_proposed":
            next_step = "可按证据引用核对复现及认领状态，保留影子派修建议。"
        elif not stage:
            next_step = MESSAGES[action]
        message = f"{visible}。依据为当前来源记录，尚待独立核验。{next_step}"
        if topic == "ci" and stage == "observed_failure":
            locations = "、".join(evidence["evidence_locations"])
            versions = "、".join(evidence["comparison_versions"])
            if locations:
                message += f"输入中的构建产物位置 {locations}。"
            if versions and evidence["comparison_present"]:
                runs = evidence.get("comparison_runs")
                detail = f"，记录 {runs} 次对照未再出现该故障" if runs else ""
                message += f"输入中的对照版本 {versions}{detail}。"
    if stage:
        evidence["next_check"] = next_step
    if stage == "baseline_correction":
        evidence["changed_fields"] = list(dict.fromkeys(re.findall(r"\b[a-z]+_[a-z_]+\b", text)))
        evidence["preview_superseded"] = bool(re.search(r"预览.{0,8}作废|收回.{0,15}预览", text))
        evidence["production_field_missing"] = bool(re.search(r"生产基线.{0,8}没有|线上没有", text))
        evidence["change_scope"] = "read_only_field" if re.search(r"只补.{0,12}读取|只补读取", text) else "unverified"
        if evidence["changed_fields"] and evidence["production_field_missing"]:
            fields = "、".join(evidence["changed_fields"])
            evidence["next_check"] = f"复查生产是否缺少 {fields}，核对候选新增读取及部署回执。"
            if disposition == "update_existing":
                preview = "此前预览依据已作废。" if evidence["preview_superseded"] else ""
                scope = "第二次发布声明只补读取。" if evidence["change_scope"] == "read_only_field" else ""
                message = f"发布更正。{preview}{scope}生产缺少 {fields} 仍需只读验证。{evidence['next_check']}"
    outcome.update(observed_action=action, proposed_message=message, disposition=disposition,
                   capability_gap=("OpenClaw mention reply unverified" if mention else
                       "read-only source claims not independently verified" if action != "no_trigger" else None))
