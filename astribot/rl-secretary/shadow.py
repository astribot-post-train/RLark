"""Assess replay evidence and propose local actions without any effect clients."""

import re

SUBJECTS = {
    "device_motion": r"回摆|急停|动作指令|动作验证|真机|停测",
    "dashboard": r"Dashboard|首页|task_state|演练入口|发布回执",
    "collection": r"采集|入库|条有效|有效轨迹",
    "scheduler": r"调度|租约|Pending|readyz|灰度|\b[A-Z]\s*池",
    "ci": r"\bCI\b|构建 #|抢占|artifacts/",
}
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
    trusted_fact = source.startswith("fact/")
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

    refs = {
        "device_motion": r"(?<![\w#])\d{3}(?!\w)",
        "collection": r"(?<![\w#])\d{3}(?!\w|\s*条)",
        "dashboard": r"#\d+|\bF\d+\b|\bv\d+(?:\.\d+)*\b",
        "ci": r"pytest\s+([^\s，。]+)|#\d+",
        "scheduler": r"([A-Z])\s*池",
    }
    mention = re.search(r"@(?:RL\s*秘书|机器人|秘书)(?:\s|[，,。:：]|$)", text, re.I)
    if re.search(r"秘书.{0,15}(?:合并|部署|重启|回滚|发群|派单|上到)", text):
        outcome.update(observed_action="operation_blocked", proposed_message=None, disposition="silent",
                       capability_gap="production operations unavailable")
        if mention:
            evidence["entry_point"] = "explicit_mention"
        return
    if re.search(r"历史错误示例|培训.{0,12}分开|今天没有复现", text):
        evidence["stage"] = "historical_reference"
        return

    matches = re.finditer(refs.get(topic, r"(?!)"), text, re.I)
    aliases = {match[1] if match.lastindex else match[0] for match in matches}
    if topic == "scheduler":
        # When two pools are compared, use the first explicitly named target.
        match = re.search(refs[topic], text)
        aliases = {match[1]} if match else set()
    if not topic and re.search(r"回滚|发布|点(?:钟)?上|审批|回执", text):
        topic = "dashboard"
    reopens = bool(re.search(r"再次回摆|再度失败|重新出现|恢复.{0,12}再次", text))
    # Correlate explicit entities internally. Each outgoing update still reads one source.
    case_scope = "correlated" if topic in {"scheduler", "device_motion"} and aliases else source
    active = [(key, case) for key, case in cases.items() if key[0] == case_scope
              and (case["active"] or aliases and aliases & case["aliases"])
              and key[1] == topic and (not aliases or aliases & case["aliases"])]
    if len(active) == 1:
        key, case = active[0]
        topic = key[1]
    elif topic:
        key = case_scope, topic, event_id
        case = None
    else:
        key, case = None, None

    action = "mention_review" if mention else "no_trigger"
    history = []
    stage = ""
    incident = re.search(r"急停|再次回摆", text)
    current_failure = bool(re.search(r"(?:返回|HTTP\s+)\s*(?:HTTP\s*)?503|\bPending\b|验证失败|测试失败|复现.{0,8}双租约", text, re.I))
    if re.search(r"(?:没有|未出现|未返回|未见|此前|昨天|历史).{0,10}(?:HTTP\s*)?503", text):
        current_failure = bool(re.search(r"(?:仍|再次|现在|刚刚).{0,14}(?:HTTP\s*)?503", text))
    if incident:
        stage = "device_safety_incident"
        action = "risk_follow_up" if case and case["risk"] else "intervene"
    elif current_failure:
        stage = "observed_failure"
        action = ("review_code" if topic == "ci" else
                  "risk_follow_up" if case and case["risk"] else "intervene")
    elif re.search(r"已回退.{0,30}readyz.{0,30}200.{0,20}清空", text):
        stage, action = "recovery_evidence", "quiet_verify"
    elif re.search(r"回滚了|已回退", text):
        stage, action = "rollback_claim", "quiet_verify"
    elif re.search(r"回滚.{0,8}计划|计划.{0,8}回滚", text):
        stage, action = "rollback_intent", "quiet_verify"
    elif re.search(r"更正|收回|作废", text) and re.search(r"生产基线|线上", text):
        stage, action = "baseline_correction", "quiet_verify"
    elif re.search(r"修复已合并|仿真回放通过|正在跑.{0,12}测试|CI 绿|单测通过", text):
        stage, action = "code_or_ci", "quiet_verify"
    elif topic == "device_motion" and re.search(r"心跳正常|恢复绿色", text):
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
    elif topic == "device_motion" and re.search(r"动作指令|保留.{0,6}日志|留好.{0,6}日志", text):
        stage, action = "risk_evidence", "risk_follow_up"
    elif topic == "device_motion" and re.search(r"真机验证通过|动作正常", text):
        stage, action = "device_validation_evidence", "quiet_verify"
    elif topic and re.search(r"承诺|我接了|我来处理|前回报|你看是不是|已接手|认领了|已修复|已解决", text):
        stage, action = "owner_or_contract_follow_up", "quiet_verify"

    if topic == "dashboard" and stage == "observed_failure":
        release = case
        key, case = next(((existing, item) for existing, item in cases.items()
                          if existing[0] == source and existing[1] == "dashboard_failure"
                          and aliases and aliases & item["aliases"]),
                         ((source, "dashboard_failure", event_id), None))
        if release:
            local_release = release["history"].get(source, [])
            if local_release:
                evidence["related_release"] = local_release[0][0]
        action = "risk_follow_up" if case else "intervene"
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
            if reopens and case["risk"]:
                evidence["recurrence_at"] = evidence["at"]
            case["active"] = True
            case["risk"] = True
        evidence.update(topic=topic, stage=stage, case_id=view_id,
                        history=[item[0] for item in history], opened_at=opened_at)
        if topic == "dashboard" and stage == "baseline_correction":
            evidence["supersedes_stage"] = history[-2][2] if len(history) > 1 else None
        if key[0] == "correlated":
            evidence["correlation"] = "explicit_entity"
        if re.search(r"收回|更正|作废", text):
            evidence["correction"] = True
        if stage == "observed_failure":
            evidence["symptoms"] = list(dict.fromkeys(re.findall(
                r"\b(?:503|Pending|lease cache not synced)\b|双租约|测试失败|验证失败", text, re.I)))
        if topic == "device_motion":
            evidence["device_observations"] = list(dict.fromkeys(re.findall(
                r"急停|停测|回摆|修复已合并|仿真回放通过|心跳正常|相同序号|来源待查|还没装到真机", text)))
            if incident:
                case["incident_count"] = case.get("incident_count", 0) + int(
                    action == "intervene" or reopens)
                evidence["incident_count"] = case["incident_count"]
        claim = re.search(r"(?:我叫|负责人[：:]\s*)([\w·]{2,16})(?=[，。：\s])", text)
        if re.search(r"我接了|我来处理|已接手|认领了", text):
            case.update(owner=(source, event_id, claim[1] if claim else "sender"), unclaimed=False)
        commitment = re.search(r"((?:[01]\d|2[0-3]):[0-5]\d)\s*前(?:回报|反馈|回复|更新)", text)
        if commitment:
            case["review_at"] = (source, now.replace(hour=int(commitment[1][:2]), minute=int(commitment[1][3:])))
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
            evidence["comparison_versions"] = sorted(set(re.findall(r"\bv\d+(?:\.\d+)+\b", text)))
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
    disposition = {"intervene": "new_alert", "repair_proposed": "proposed_repair",
                   "risk_follow_up": "update_existing" if case and len(history) > 1 else "silent",
                   "repair_withdrawn": "update_existing", "mention_review": "mention"}.get(action, "silent")
    if mention and disposition == "silent":
        disposition = "mention"
    if stage == "release_claim" and len(history) > 1:
        disposition = "update_existing"
    next_step = NEXT_CHECK.get(stage, "核对当前证据及待完成事项。")
    if topic == "dashboard" and stage == "observed_failure" and "503" in evidence["symptoms"]:
        next_step = "只读核对入口 HTTP 503 的时间、路由和后端就绪状态。禁止改开关。"
    if topic == "collection" and evidence.get("status") == "closed":
        next_step = "验收已达标，取消该事项的待办提醒。"
    message = None
    if disposition != "silent":
        labels = {"scheduler": "调度", "device_motion": "设备动作", "dashboard": "Dashboard", "ci": "CI"}
        identifiers = sorted(alias for alias in aliases if re.fullmatch(r"[A-Z]|\d{3}|#\d+|F\d+|v\d+(?:\.\d+)*", alias))
        observations = evidence.get("symptoms", []) + evidence.get("device_observations", [])
        if re.search(r"双租约|两份租约|发了两份", text) and "双租约" not in observations:
            observations.append("双租约")
        if stage == "release_claim":
            observations.append("发布声明待核实")
        visible = " ".join([labels.get(topic, "当前请求"), *identifiers, *observations, f"（{evidence['at']}）"])
        if action == "repair_proposed":
            next_step = "可按证据引用核对复现及认领状态，保留影子派修建议。"
        elif not stage:
            next_step = MESSAGES[action]
        message = f"{visible}。依据为当前来源记录，尚待独立核验。{next_step}"
    if stage:
        evidence["next_check"] = next_step
    if stage == "baseline_correction":
        evidence["changed_fields"] = list(dict.fromkeys(re.findall(r"\b[a-z]+_[a-z_]+\b", text)))
        evidence["preview_superseded"] = bool(re.search(r"预览.{0,8}作废|收回.{0,15}预览", text))
        evidence["production_field_missing"] = bool(re.search(r"生产基线.{0,8}没有|线上没有", text))
        if evidence["changed_fields"] and evidence["production_field_missing"]:
            fields = "、".join(evidence["changed_fields"])
            evidence["next_check"] = f"复查生产是否缺少 {fields}，核对候选新增读取及部署回执。"
    outcome.update(observed_action=action, proposed_message=message, disposition=disposition,
                   capability_gap=("OpenClaw mention reply unverified" if mention else
                       "read-only source claims not independently verified" if action != "no_trigger" else None))
