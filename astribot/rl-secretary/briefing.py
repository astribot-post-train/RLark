"""Preview or deliver the weekday briefing using the existing bot route."""

import argparse
from datetime import datetime
from hashlib import sha256
import fcntl
import json
import os
from pathlib import Path
import sqlite3
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
import activity22
import notify
from release_card import encode, md
import verification


def render(db, slot, day, stale=False, uncertain=False, since=""):
    start, end = verification.window(day, slot)
    morning = slot == "morning"
    notes = {}
    seen = set()
    items = sorted((json.loads(raw) for raw, in db.execute("select data from board_items")),
                   key=lambda item: item["event"][0])
    for item in items:
        when, kind, who, _, repo, _ = item["event"]
        if kind == "开发" and item.get("structured"):
            identity = tuple(item["event"][1:]) + (item["topic"], item["headline"], item["focus"])
            if identity in seen:
                continue
            seen.add(identity)
        elif kind not in ("上线", "回滚"):
            continue
        if (start < when if morning else start <= when) and since < when <= end:
            notes[(repo, item["topic"])] = item
    latest = sorted(notes.values(), key=lambda item: item["event"][0], reverse=True)
    cases = verification.cases(db)
    outstanding = [case for case in cases if case["status"] != "closed"]
    if morning:
        carryovers = [case for case in outstanding if case["opened"][:10] < str(day)]
        priorities = [case for case in outstanding if case["opened"][:10] == str(day)]
        sections = [("跨日待办", carryovers), ("今日优先核实", priorities)]
    else:
        sections = [("阻塞与待核实", outstanding)]
    body = []
    if stale:
        body.append(md("**采集失败** · 本次使用已保存的公开记录，未确认最新状态。请复查公开开发记录。"))
    if uncertain:
        body.append(md("**投递待核对** · 有早报或晚报缺少投递回执。请先核对共享群历史。"))
    for title, entries in sections:
        body.append(md(f"**{title}**\n" + ("\n\n".join(verification.line(case) for case in entries[:8])
                                            if entries else "暂无已收录事项。")))
        if len(entries) > 8:
            body.append(md(f"另有 {len(entries) - 8} 项待复查，详见公开开发记录。"))
    completed = []
    for item in latest[:8]:
        when, kind, who, _, repo, _ = item["event"]
        source = f"{when} · {who}"
        if item["url"]:
            source = f"[{source}]({item['url']})"
        completed.append(f"• **{notify.board.NAMES[repo]} · {item['topic']}** · {item['headline']}（{source}）")
    for case in (case for case in cases if max(start, since) < case.get("closed", "") <= end):
        repo = activity22.REPOS[case["repo"]]
        url = f"https://github.com/astribot-post-train/{repo}/commit/{case['close_revision']}"
        completed.insert(0, f"• **核实完成** · {case['topic']} · {case['check']}（[{case['closed']}]({url})）")
    body.append(md(("**近期记录与进展**" if morning else "**今日已记录完成项**") + "\n"
                   + ("\n".join(completed[:12]) or "本窗口暂无新进展记录。")))
    payload = encode("RL 秘书 · 工作日早报" if morning else "RL 秘书 · 工作日晚报",
                  f"{day} · 北京时间", body,
                  "orange" if stale or uncertain or any(case["status"] == "failed" for case in outstanding) else "blue")
    # Compare evidence identifiers independently of the title and carryover layout.
    state = sorted((case["evidence"], case["status"]) for case in outstanding)
    fingerprint = sha256(json.dumps([state, stale, uncertain]).encode()).hexdigest()
    return payload, fingerprint, bool(outstanding or stale or uncertain), bool(completed)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("slot", choices=("morning", "evening"))
    parser.add_argument("--send", action="store_true", help="deliver to the configured shared group")
    args = parser.parse_args()
    os.umask(0o077)
    now = datetime.now(notify.TZ)
    stamp = now.strftime("%Y-%m-%d %H:%M")
    day = now.date()
    if args.send and (day.weekday() >= 5 or stamp < verification.window(day, args.slot)[1]):
        print("No current weekday slot is due")
        return
    if not args.send:
        with sqlite3.connect("file:" + str(notify.STATE) + "?mode=ro", uri=True) as db:
            preview = sqlite3.connect(":memory:")
            db.backup(preview)
        print(render(preview, args.slot, day, stale=not notify.refresh_public_notes(preview, stamp, days=4))[0])
        return

    with (notify.STATE.parent / "board.lock").open("a") as lock, sqlite3.connect(notify.STATE) as db:
        fcntl.flock(lock, fcntl.LOCK_EX)
        deliver(db, args.slot, now, notify.deliver)


def deliver(db, slot, now, send):
    day = now.date()
    stamp = now.strftime("%Y-%m-%d %H:%M")
    key = f"rl506-{slot}-{day}"
    db.execute("""create table if not exists briefing_receipts (
        id text primary key, receipt text, stamp text not null, fingerprint text not null)""")
    previous = db.execute("select receipt from briefing_receipts where id=?", (key,)).fetchone()
    if previous:
        if previous[0] is None:
            raise RuntimeError("Briefing delivery uncertain. Check the shared group before recovery.")
        return
    uncertain = db.execute("select 1 from briefing_receipts where receipt is null limit 1").fetchone()
    last = db.execute("""select stamp,fingerprint from briefing_receipts
        where receipt is not null and receipt != '' order by stamp desc limit 1""").fetchone()
    stale = not notify.refresh_public_notes(db, stamp, days=4)
    payload, fingerprint, has_state, has_progress = render(db, slot, day, stale=stale,
        uncertain=bool(uncertain), since=last[0] if last else "")
    send_needed = has_progress or (fingerprint != last[1] if last else has_state)
    with db:
        for rowid, raw in db.execute("select rowid,data from verification_cases").fetchall():
            case = json.loads(raw)
            if case["status"] != "closed" and case["next_check"] <= stamp:
                case["next_check"] = verification.next_check(stamp)
                db.execute("update verification_cases set data=? where rowid=?",
                           (json.dumps(case, ensure_ascii=False), rowid))
    with db:
        db.execute("insert into briefing_receipts values(?,?,?,?)",
                   (key, None if send_needed else "", verification.window(day, slot)[1], fingerprint))
    if not send_needed:
        print("No public development change for", key)
        return
    receipt = send(key, payload)
    with db:
        db.execute("update briefing_receipts set receipt=? where id=?", (receipt, key))


if __name__ == "__main__":
    main()
