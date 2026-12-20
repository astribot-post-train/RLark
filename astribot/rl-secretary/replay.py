"""Replay Item 506 with isolated state and a fake delivery backend."""

from datetime import date, datetime
import json
from pathlib import Path
import sqlite3
import tempfile
import unittest
from unittest.mock import Mock, patch

import activities
import activity22
import briefing
import notify
import verification


def note(seq, clock, topic, *, stage="等真机验证", check="确认笔尖插入帽口",
         progress="完成对接改动", component="robot", reporter="shuaisong"):
    data = dict(stamp=clock, kind="开发", author=reporter, repo="fleet",
                component=component, sha="e123456", fields={
                    "功能名称": topic, "开发目标": "确认机器人验收结果", "当前阶段": stage,
                    "本次完成": progress, "下一步": check,
                })
    return seq, activity22.identity(data), data


def attention(seq=2):
    data = dict(stamp="2026-12-18 18:20", kind="注意", author="alexfu", repo="fleet",
                component="deepseek", sha="a123456", fields={
                    "问题": "314 盖笔帽准备完成，待现场验证", "影响范围": "314 设备验收",
                    "需要协助": "请现场同事确认场景后在 314 上按开始",
                })
    return seq, activity22.identity(data), data


NOW = "2026-12-21 18:30"
DAY = date.fromisoformat(NOW[:10])


class Replay(unittest.TestCase):
    def test_cross_day_restart_dedup_and_explicit_close(self):
        first = note(1, "2026-12-18 18:10", "083 盖笔帽对接")
        other = attention()
        repeated = note(3, "2026-12-19 08:10", "083 盖笔帽对接")
        bad = note(4, "2026-12-19 13:00", "083 盖笔帽对接", stage="验证通过",
                   progress="已验证：确认手腕标定")
        failed = note(5, "2026-12-20 10:00", "083 盖笔帽对接", stage="真机验证失败")
        close = note(6, "2026-12-21 11:00", "083 盖笔帽对接", stage="真机验证通过",
                     progress="已验证：确认笔尖插入帽口")
        wrong_component = note(6, "2026-12-21 10:00", "083 盖笔帽对接", stage="真机验证通过",
                               component="other", progress="已验证：确认笔尖插入帽口")
        close = (7, *close[1:])
        with tempfile.TemporaryDirectory() as tmp:
            database = Path(tmp) / "notify.sqlite"
            with sqlite3.connect(database) as db:
                notify.board.prepare(db)
                verification.reconcile(db, [other, first, other, repeated, bad], NOW)
                cases = verification.cases(db)
                self.assertEqual(len(cases), 2)
                case083 = next(case for case in cases if "083" in case["topic"])
                self.assertEqual(case083["stamp"], first[2]["stamp"])
                self.assertEqual(case083["status"], "pending")
                self.assertEqual(case083["owner"], "未知")
                self.assertEqual(case083["next_check"], "2026-12-18 18:30")
                self.assertIn("确认笔尖插入帽口", case083["close_condition"])
                morning = briefing.render(db, "morning", DAY)[0]
                self.assertIn("跨日待办", morning)
                self.assertIn("314", morning)
                self.assertIn("083", morning)
            db.close()
            with sqlite3.connect(database) as db:
                verification.reconcile(db, [wrong_component, failed], NOW)
                self.assertEqual(verification.cases(db)[0]["status"], "failed")
                self.assertIn("核验失败／受阻", briefing.render(db, "evening", DAY)[0])
                verification.reconcile(db, [close], NOW)
                cases = verification.cases(db)
                self.assertEqual([case["status"] for case in cases], ["closed", "pending"])
                self.assertIn("核实完成", briefing.render(db, "evening", DAY)[0])
                before = db.total_changes
                self.assertEqual(verification.reconcile(db, [close], NOW), 0)
                self.assertEqual(db.total_changes, before)

    def test_close_requires_same_topic_and_real_device_evidence_and_can_reopen(self):
        timestamps = ("2026-12-18 18:20", "2026-12-19 08:00", "2026-12-20 10:00",
                      "2026-12-21 09:40", "2026-12-21 10:00")
        _, _, pending = attention(1)
        topic = "314 盖笔帽现场验收"
        pending["fields"]["问题名称"] = topic
        check = pending["fields"]["需要协助"]
        unrelated = note(2, timestamps[1], "别的设备现场验收", component="deepseek",
                         stage="真机验证通过", progress="已验证：" + check)
        generic = note(3, timestamps[2], topic, component="deepseek", stage="验证通过",
                       progress="已验证：" + check)
        verified = note(4, timestamps[3], topic, component="deepseek", stage="真机验证通过",
                        progress="已验证：" + check)
        reopened = dict(pending, stamp=timestamps[4])
        with sqlite3.connect(":memory:") as db:
            verification.reconcile(db, [(1, activity22.identity(pending), pending), unrelated, generic], NOW)
            self.assertEqual(verification.cases(db)[0]["status"], "pending")
            verification.reconcile(db, [verified], NOW)
            self.assertEqual(verification.cases(db)[0]["status"], "closed")
            verification.reconcile(db, [(5, activity22.identity(reopened), reopened)], NOW)
            self.assertEqual(verification.cases(db)[0]["status"], "pending")
            self.assertEqual(verification.cases(db)[0]["opened"], timestamps[4])

    def test_feed_error_keeps_cached_state(self):
        with sqlite3.connect(":memory:") as db:
            verification.reconcile(db, [attention(1)], NOW)
            with self.assertRaisesRegex(ValueError, "sequence gap"):
                verification.reconcile(db, [attention(3)], NOW)
            with patch("activities.fetch", side_effect=TimeoutError):
                self.assertFalse(notify.refresh_public_notes(db, NOW))
            summary = briefing.render(db, "evening", DAY, stale=True, uncertain=True)[0]
            self.assertIn("采集失败", summary)
            self.assertIn("投递待核对", summary)
            self.assertIn("314", summary)

    def test_card_limits_and_preserves_detail(self):
        with sqlite3.connect(":memory:") as db:
            notify.board.prepare(db)
            records = [note(seq, "2026-12-21 10:00", f"设备 {seq} 盖笔帽对接") for seq in range(1, 6)]
            verification.reconcile(db, records, NOW)
            activities.ingest(db, records, NOW[:10])
            note_items = notify.board.read_items(db, "fleet/" + NOW[:10])
            release = dict(event=["2026-12-21 09:10", "上线", "alexfu", "robot", "fleet", "e543211"],
                           topic="robot", headline="完成发布", url="https://example.invalid/release",
                           details=["用户影响 · 保留使用说明"], docs=[], site=None, check="", urgent=False)
            card = json.loads(notify.board.render(note_items + [release], "https://example.invalid/ledger",
                              adviser=lambda _: "模型推测", checks=verification.cases(db)))
            elements = card["body"]["elements"]
            self.assertEqual(elements[0]["content"].count("**待核实**"), 3)
            self.assertIn("已记录进展", elements[1]["content"])
            self.assertTrue(any(item.get("expanded") is False and
                                item.get("header", {}).get("title", {}).get("content") == "辅助判断 · 待复核"
                                for item in elements))
            self.assertIn("保留使用说明", json.dumps(elements, ensure_ascii=False))

    def test_delivery_receipt_survives_failure_and_escalates(self):
        morning = datetime.fromisoformat("2026-12-21 09:30")
        evening = datetime.fromisoformat(NOW)
        with sqlite3.connect(":memory:") as db, patch("activities.fetch", return_value=[attention(1)]):
            send = Mock(side_effect=[TimeoutError("no receipt"), "fake-evening"])
            with self.assertRaises(TimeoutError):
                briefing.deliver(db, "morning", morning, send)
            with self.assertRaisesRegex(RuntimeError, "delivery uncertain"):
                briefing.deliver(db, "morning", morning, send)
            briefing.deliver(db, "evening", evening, send)
            briefing.deliver(db, "evening", evening, send)
            self.assertEqual(send.call_count, 2)
            self.assertEqual(send.call_args.args[0], "rl506-evening-2026-12-21")
            self.assertIn("投递待核对", send.call_args.args[1])
            self.assertEqual(verification.cases(db)[0]["next_check"], "2026-12-22 09:30")

    def test_empty_and_unchanged_windows_do_not_deliver(self):
        morning = datetime.fromisoformat("2026-12-21 09:30")
        evening = datetime.fromisoformat(NOW)
        next_morning = datetime.fromisoformat("2026-12-22 09:30")
        initial = note(1, "2026-12-21 10:00", "083 盖笔帽对接")
        duplicate = note(2, "2026-12-22 08:00", "083 盖笔帽对接")
        send = Mock(return_value="fake-evening")
        with sqlite3.connect(":memory:") as db, patch("activities.fetch",
                side_effect=[[], [initial], [duplicate, initial]]):
            briefing.deliver(db, "morning", morning, send)
            send.assert_not_called()
            briefing.deliver(db, "evening", evening, send)
            briefing.deliver(db, "morning", next_morning, send)
            self.assertEqual(send.call_count, 1)
            self.assertEqual(verification.cases(db)[0]["next_check"], "2026-12-22 18:30")

    def test_no_change_still_has_briefing(self):
        with sqlite3.connect(":memory:") as db:
            notify.board.prepare(db)
            self.assertIn("暂无新进展", briefing.render(db, "morning", DAY)[0])
            self.assertEqual(verification.window(DAY, "morning"),
                             ("2026-12-18 18:30", "2026-12-21 09:30"))


if __name__ == "__main__":
    unittest.main(verbosity=2)
