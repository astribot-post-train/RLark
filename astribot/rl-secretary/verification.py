"""Track public devlog checks using the existing notification database."""

from datetime import datetime, timedelta
import json
import re

import activity22

PENDING = re.compile(r"待.{0,6}(?:核实|验证|验收|确认|复测)|等.{0,6}(?:核实|验证|验收|确认|复测|真机)"
                     r"|未(?:上)?真机|未(?:现场|真机)?(?:验收|验证|核实|确认)|请.{0,18}(?:确认|验证|验收|复测)")
FAILED = re.compile(r"(?:验证|复测|验收|核验).{0,8}(?:失败|未通过|不通过)|阻塞|中断|强杀|失效")
PASSED = {"验证通过", "真机验证通过", "验收通过", "复测通过", "现场确认完成", "现场验证通过"}
OWNERS = r"alexfu|cailiang|shuaisong"


def prepare(db):
    db.execute("create table if not exists verification_cursor (id integer primary key, seq integer not null)")
    db.execute("create table if not exists verification_events (id text primary key, stamp text not null)")
    db.execute("""create table if not exists verification_cases (
        repo text, component text, topic text, data text not null,
        primary key (repo, component, topic))""")


def reconcile(db, records, now):
    """Consume each validated public note once, retaining the last good state on errors."""
    prepare(db)
    cursor = db.execute("select seq from verification_cursor where id=1").fetchone()
    cursor = cursor[0] if cursor else 0
    # Bootstrap from the last week of the public feed, then retain open cases indefinitely.
    bootstrap = (datetime.strptime(now, "%Y-%m-%d %H:%M").date() - timedelta(days=7)).isoformat()
    incoming = {}
    for seq, evidence, note in records:
        if type(seq) is not int or seq < 1 or activity22.identity(note) != evidence:
            raise ValueError("invalid public note identity")
        if seq in incoming and incoming[seq] != (evidence, note):
            raise ValueError("conflicting public note sequence")
        incoming[seq] = evidence, note
    new = sorted(seq for seq in incoming if seq > cursor)
    if (new and cursor and new[0] > cursor + 1
            or any(second != first + 1 for first, second in zip(new, new[1:]))
            or cursor and max(incoming, default=0) < cursor):
        raise ValueError("public note feed has a sequence gap")

    with db:
        for seq in new:
            evidence, note = incoming[seq]
            activity22.validate(note)
            stamp, kind, reporter, repo, component, revision, fields = (
                note[key] for key in ("stamp", "kind", "author", "repo", "component", "sha", "fields"))
            if stamp > now:
                raise ValueError("public note is in the future")
            if not cursor and stamp[:10] < bootstrap:
                continue
            if not db.execute("insert or ignore into verification_events values(?,?)",
                              (evidence, stamp)).rowcount:
                continue
            fingerprint = activity22.identity({key: value for key, value in note.items() if key != "stamp"})
            topic = fields.get("功能名称") or fields.get("问题名称") or fields["问题"]
            key = (repo, component, topic)
            row = db.execute("select data from verification_cases where repo=? and component=? and topic=?", key).fetchone()
            previous = json.loads(row[0]) if row else {}
            if kind == "开发":
                stage, progress, check = (fields[key] for key in ("当前阶段", "本次完成", "下一步"))
                problem = stage
                requested = fields.get("需要协助", "")
                status = "failed" if FAILED.search(stage) else "pending" if PENDING.search(stage) else ""
                if not status and PENDING.search(requested):
                    status, check = "pending", requested
            else:
                problem, check = (fields[key] for key in ("问题", "需要协助"))
                progress, requested = fields["影响范围"], check
                status = "failed" if FAILED.search(problem) else (
                    "pending" if PENDING.search(check) else "blocker")

            if kind == "开发" and stage in PASSED and progress.startswith("已验证："):
                if (previous and previous["status"] != "closed" and stamp > previous["stamp"]
                        and progress == "已验证：" + previous["check"]
                        and (not previous["real_device"] or stage in {"真机验证通过", "现场验证通过"})):
                    previous.update(status="closed", closed=stamp, close_evidence=evidence, close_revision=revision)
                    db.execute("update verification_cases set data=? where repo=? and component=? and topic=?",
                               (json.dumps(previous, ensure_ascii=False), *key))
                continue
            if not status:
                continue

            if stamp < previous.get("stamp", "") or stamp <= previous.get("closed", ""):
                continue
            if previous.get("status") != "closed" and previous.get("fingerprint") == fingerprint:
                continue
            real_device = bool(re.search("真机|现场", problem + check + fields.get("当前阶段", "")))
            owner = re.search(rf"(?:^|[，；。])(?:请|负责人[：:]\s*)?({OWNERS})(?![\w.-])", requested)
            case = dict(status=status, kind=kind, stamp=stamp, reporter=reporter, repo=repo,
                        topic=topic, progress=progress, check=check, problem=problem, evidence=evidence,
                        revision=revision, fingerprint=fingerprint, real_device=real_device or (
                            previous.get("status") != "closed" and previous.get("real_device", False)),
                        next_check=next_check(stamp), owner=owner[1] if owner else previous.get("owner", "未知"),
                        opened=previous.get("opened", stamp) if previous.get("status") != "closed" else stamp,
                        close_condition="公开记录明确确认：" + check)
            db.execute("insert or replace into verification_cases values(?,?,?,?)",
                       (*key, json.dumps(case, ensure_ascii=False)))
        if new:
            db.execute("insert or replace into verification_cursor values(1,?)", (new[-1],))
    return len(new)


def cases(db, repo=None):
    if not db.execute("select 1 from sqlite_master where name='verification_cases'").fetchone():
        return []
    rows = db.execute("select data from verification_cases where repo=? or ? is null", (repo, repo))
    return sorted((json.loads(raw) for raw, in rows), key=lambda item: (
        item["status"] == "failed", item["status"] == "blocker", item["stamp"]), reverse=True)


def line(case, show_topic=True):
    label = {"failed": "核验失败／受阻", "blocker": "需协助", "pending": "待核实"}[case["status"]]
    stamp = case["stamp"]
    source = f"{stamp} · {case['reporter']}"
    if case["revision"]:
        url = f"https://github.com/astribot-post-train/{activity22.REPOS[case['repo']]}/commit/{case['revision']}"
        source = f"[{source}]({url})"
    return (f"**{label}** · " + (f"{case['topic']} · " if show_topic and case["topic"] != case["problem"] else "") +
            f"{case['problem']}（{source}）\n"
            f"负责人：{case['owner']} · 下一步：{case['check']}")


def window(day, slot):
    if slot == "evening":
        return f"{day} 00:00", f"{day} 18:30"
    previous = day - timedelta(days=1)
    while previous.weekday() >= 5:
        previous -= timedelta(days=1)
    return f"{previous} 18:30", f"{day} 09:30"


def next_check(stamp):
    day = datetime.strptime(stamp, "%Y-%m-%d %H:%M").date()
    if day.weekday() < 5:
        for slot in ("09:30", "18:30"):
            if stamp < f"{day} {slot}":
                return f"{day} {slot}"
    day += timedelta(days=1)
    while day.weekday() >= 5:
        day += timedelta(days=1)
    return f"{day} 09:30"
