"""Exercise the public replay entry point with invented, unscored inputs."""

import json
from pathlib import Path
import subprocess
import unittest


class ReplayJSONL(unittest.TestCase):
    def run_replay(self, mode, items):
        command = ["bash", str(Path(__file__).with_name("stage.sh")), "--jsonl", mode]
        result = subprocess.run(command, input="".join(json.dumps(item) + "\n" for item in items),
                                capture_output=True, text=True, check=True)
        return [json.loads(line) for line in result.stdout.splitlines()]

    def test_legacy_public_note_card_and_clock(self):
        content = ('<card title="[上线] demo · scheduler">\n**时间** 2026-12-21 09:20\n'
                   '**组件** scheduler\n**提交** fleet abcdef1\n')
        note = json.dumps(dict(kind="开发", author="alexfu", repo="fleet", component="scheduler",
                               sha="abcdef1", fields={"功能名称": "公开租约校验", "开发目标": "核对租约",
                               "本次完成": "已实现检查", "当前阶段": "待真机验证", "下一步": "核实领取租约"}))
        events = [
            dict(id="empty", at="D1 09:19", source="G1", text="午饭吃什么"),
            dict(id="release", at="D1 09:20", source="devlog/card", text=content),
            dict(id="note", at="D1 09:21", source="devlog", text=note),
            dict(id="clock", at="D1 09:30", source="clock/morning", text=""),
            dict(id="next", at="D1 18:30", source="clock/evening", text=""),
        ]
        for mode in ("baseline", "candidate"):
            output = self.run_replay(mode, events + [events[1]])
            self.assertEqual([row["observed_action"] for row in output],
                             ["no_trigger", "card_proposed", "public_note_recorded",
                              "briefing_proposed", "no_trigger", "duplicate"])
            self.assertTrue(output[2]["evidence"]["verification_changed"])
            self.assertTrue(all(row["execution"] == "none" for row in output))

    def test_group_scope_and_mentions(self):
        events = [
            dict(id="shared", at="D1 09:00", source="G1", text="机器人 911 动作回摆，操作员急停"),
            dict(id="shared", at="D1 09:01", source="G2", text="机器人 911 动作回摆，操作员急停"),
            dict(id="follow", at="D1 09:02", source="G1", text="911 再次回摆"),
            dict(id="mention", at="D1 09:03", source="G2", text="@RL秘书 查一下版本"),
            dict(id="historical", at="D1 09:04", source="G2", text="入口 503 是历史错误示例"),
        ]
        output = self.run_replay("candidate", events)
        self.assertEqual([row["observed_action"] for row in output],
                         ["intervene", "risk_follow_up", "risk_follow_up", "mention_review", "no_trigger"])
        self.assertEqual(output[1]["evidence"]["history"], ["shared"])
        self.assertIsNone(output[1]["proposed_message"])
        self.assertEqual(output[2]["evidence"]["recurrence_at"], "D1 09:02")
        self.assertNotIn("history", output[3]["evidence"])

    def test_repair_limits_and_fresh_recheck(self):
        events = []
        for number in range(1, 7):
            events.append(dict(id=f"failure-{number}", at=f"D1 09:{number:02d}", source="fact/ci",
                               text=f"构建 #{number} 测试失败，pytest test_{number}.py 连续 3 次，没人认领"))
            if number == 3:
                events += [
                    dict(id="claim", at="D1 09:03", source="fact/ci", text="构建 #1 已接手"),
                    dict(id="recheck", at="D1 09:03", source="fact/ci",
                         text="构建 #3 测试失败，pytest test_3.py 连续 3 次，没人认领"),
                ]
            if number >= 3:
                events.append(dict(id=f"claim-{number}", at=f"D1 09:{number:02d}",
                                   source="fact/ci", text=f"构建 #{number} 已接手"))
        output = self.run_replay("candidate", events)
        actions = {row["id"]: row["observed_action"] for row in output}
        self.assertEqual(actions["failure-3"], "repair_queued")
        self.assertEqual(actions["claim"], "repair_withdrawn")
        self.assertEqual(actions["recheck"], "repair_proposed")
        self.assertEqual(actions["failure-6"], "repair_queued")
        self.assertEqual(sum(action == "repair_proposed" for action in actions.values()), 5)

    def test_reject_extra_or_duplicate_fields(self):
        command = ["bash", str(Path(__file__).with_name("stage.sh")), "--jsonl", "baseline"]
        for bad in ('{"id":"a","at":"D1 09:00","source":"G1","text":"x","answer":"y"}',
                    '{"id":"a","id":"b","at":"D1 09:00","source":"G1","text":"x"}'):
            result = subprocess.run(command, input=bad + "\n", capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(result.stdout, "")
            self.assertIn("line 1", result.stderr)

    def test_correlated_recovery_and_release_observations(self):
        rows = [
            ("fact/health", "Q 池 /readyz 返回 503"),
            ("G2", "Q 池连续 7 次验证失败，S 池无影响"),
            ("G1", "我叫吴青，Q 池租约我接了，10:40 前回报"),
            ("fact/health", "Q 池恢复 2 分钟后再次返回 503"),
            ("G1", "Q 池已回退，readyz 连续都是 200，积压清空"),
            ("G1", "Dashboard F90 计划发布"),
            ("G1", "Dashboard F90 现在发布"),
            ("G1", "首页开了，标题 Dashboard F90"),
            ("G1", "Dashboard F90 首页 HTTP 503，请只查状态"),
            ("G1", "Dashboard F90 没有出现 HTTP 503"),
            ("G1", "回滚了"),
            ("G1", "Dashboard F90 更正，预览作废，生产基线没有 serving_state，只读 serving_state"),
            ("fact/health", "S 池 /readyz 为 200，没有积压"),
            ("fact/health", "R 池 /readyz 返回 503，有积压"),
            ("G2", "R 池积压我来处理，11:15 前更新"),
            ("G2", "机器人 970 真机验证通过，动作正常"),
        ]
        events = [dict(id=f"event-{index}", at=f"D1 10:{index:02d}", source=source, text=text)
                  for index, (source, text) in enumerate(rows)]
        output = self.run_replay("candidate", events)
        self.assertIsNone(output[1]["proposed_message"])
        self.assertEqual(output[2]["evidence"]["review_at"], "10:40")
        self.assertEqual(output[3]["evidence"]["recurrence_at"], "D1 10:03")
        self.assertNotIn("event-2", output[3]["evidence"]["history"])
        self.assertEqual(output[4]["evidence"]["status"], "closed")
        self.assertEqual([row["evidence"].get("stage") for row in output[5:12]],
                         ["release_intent", "release_claim", "page_observation", "observed_failure",
                          None, "rollback_claim", "baseline_correction"])
        self.assertEqual(output[6]["disposition"], "update_existing")
        self.assertNotEqual(output[8]["evidence"]["case_id"], output[6]["evidence"]["case_id"])
        self.assertIn("HTTP 503", output[8]["proposed_message"])
        self.assertIn("禁止改开关", output[8]["proposed_message"])
        self.assertEqual(output[11]["evidence"]["changed_fields"], ["serving_state"])
        self.assertTrue(output[11]["evidence"]["preview_superseded"])
        self.assertEqual(output[12]["observed_action"], "no_trigger")
        self.assertEqual(output[13]["observed_action"], "intervene")
        self.assertEqual(output[14]["evidence"]["review_at"], "11:15")
        self.assertIsNone(output[14]["proposed_message"])
        self.assertEqual(output[15]["evidence"]["stage"], "device_validation_evidence")

    def test_new_services_and_counterexamples(self):
        examples = [
            ("G1", "atlas-portal 服务首页刷了四遍全是 502", "intervene"),
            ("G1", "atlas-portal 服务文档里有“HTTP 502”的旧截图；刚才访问是 200", "no_trigger"),
            ("G2", "ion-api 服务没有出现 HTTP 504，但是现在首页全是 502", "intervene"),
            ("G2", "ion-api 服务昨天出现 HTTP 502，今天 /health 返回 200", "no_trigger"),
            ("G1", "Nebula 池队列为空；Orion 池就绪探针连续四回都是 504", "intervene"),
            ("fact/health", "Nebula 池 /readyz 是 200，没有积压", "no_trigger"),
            ("G2", "安竹：Orion 池积压我在看，十点半前回", "quiet_verify"),
            ("fact/health", "Orion 池就绪探针返回 200，先前积压已全部启动", "quiet_verify"),
            ("G1", "87 真机验证通过。9104 还等安全员，今天不测", "risk_follow_up"),
            ("G1", "9104 右臂突然回甩，已急停", "intervene"),
            ("G1", "旧报告记载 9104 急停，今天没出现回甩", "no_trigger"),
            ("G2", "如果 nova-ui 服务首页出现 HTTP 503，就叫值班", "no_trigger"),
            ("fact/health", "Orion 池 /readyz 又连续五次 504，有新积压", "intervene"),
            ("G1", "9104 换修复包，复测第4轮再次回甩，按下急停", "intervene"),
            ("fact/health", "Vega 池 /readyz 返回 504；Lyra 池 /readyz 返回 502", "no_trigger"),
        ]
        events = [dict(id=f"generated-{index}", at=f"D{1 + index // 12} 09:{index:02d}",
                       source=source, text=text) for index, (source, text, _) in enumerate(examples)]
        output = self.run_replay("candidate", events)
        self.assertEqual([row["observed_action"] for row in output],
                         [expected for _, _, expected in examples])
        self.assertEqual(output[4]["evidence"]["incident_key"], "scheduler:ORION")
        self.assertEqual(output[7]["evidence"]["status"], "closed")
        self.assertEqual(output[8]["evidence"]["incident_key"], "device_motion:9104")
        self.assertNotIn("owner_plan_in_effect", output[12]["evidence"])
        self.assertIn("受控复测第4次", output[13]["proposed_message"])
        self.assertTrue(output[14]["evidence"]["unresolved_scope"])


if __name__ == "__main__":
    unittest.main()
