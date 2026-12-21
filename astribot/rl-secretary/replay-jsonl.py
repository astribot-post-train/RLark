"""Replay the supported secretary entry points with local evidence and in-memory receipts."""

from contextlib import redirect_stdout
from datetime import datetime, timedelta
from pathlib import Path
import json
import re
import sqlite3
import sys
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parent))
import activities
import activity22
import briefing
import notify
import verification

FIELDS = {"id", "at", "source", "text"}


def input_pairs(pairs):
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError("duplicate JSON key")
    return fields


def replay():
    records = []
    seen = {}
    day_one = datetime(2026, 12, 21)
    last_now = datetime.min
    candidate = sys.argv[1] == "candidate"
    if candidate:
        import shadow
    cases = {}
    with (sqlite3.connect(":memory:") as db,
          patch.object(activities, "fetch", lambda: records),
          patch.object(notify, "WIKI", "https://example.invalid/ledger")):
        db.executescript("""create table baseline(position integer not null);
            insert into baseline values(0);
            create table delivery(id text primary key, source text, created real, receipt text);""")
        for line_number, raw in enumerate(sys.stdin, 1):
            try:
                item = json.loads(raw, object_pairs_hook=input_pairs)
                if (not isinstance(item, dict) or item.keys() != FIELDS
                        or any(type(value) is not str for value in item.values())):
                    raise ValueError("expected exactly id, at, source, text as strings")
                if not item["id"] or not item["source"]:
                    raise ValueError("expected nonempty id and source")
                if match := re.fullmatch(r"D([1-9][0-9]{0,5}) ((?:[01][0-9]|2[0-3]):[0-5][0-9])", item["at"]):
                    day = day_one + timedelta(days=int(match[1]) - 1)
                    now = datetime.fromisoformat(f"{day.date()} {match[2]}")
                else:
                    now = datetime.strptime(item["at"], "%Y-%m-%d %H:%M")
                if (item["source"], item["id"]) not in seen and now < last_now:
                    raise ValueError("out-of-order timestamp")
            except (ValueError, OverflowError):
                raise SystemExit(f"line {line_number}: invalid JSONL shape or timestamp") from None

            event_id, source, text = (item[key] for key in ("id", "source", "text"))
            stamp = now.strftime("%Y-%m-%d %H:%M")
            outcome = dict(id=event_id, observed_action="no_trigger", proposed_message=None,
                           evidence=dict(at=item["at"], source=source), capability_gap=None,
                           disposition="silent", execution="none")
            identity = source, event_id
            if identity in seen:
                first_line, original = seen[identity]
                outcome["observed_action"] = "duplicate" if original == item else "conflicting_event"
                outcome["evidence"]["first_line"] = first_line
            elif source == "devlog":
                try:
                    note = activity22.validate(dict(json.loads(text, object_pairs_hook=input_pairs), stamp=stamp))
                except (KeyError, TypeError, ValueError):
                    outcome.update(observed_action="rejected", capability_gap="invalid structured public note")
                else:
                    before = verification.cases(db)
                    key = activity22.identity(note)
                    already_recorded = any(previous_key == key for _, previous_key, _ in records)
                    if not already_recorded:
                        records.append((len(records) + 1, key, note))
                    if already_recorded:
                        outcome.update(observed_action="duplicate")
                        outcome["evidence"]["public_note"] = key
                    elif not notify.refresh_public_notes(db, stamp):
                        records.pop()
                        outcome.update(observed_action="feed_unavailable", capability_gap="public feed refresh failed")
                    else:
                        after = verification.cases(db)
                        outcome.update(observed_action="public_note_recorded")
                        outcome["evidence"].update(public_note=key, verification_changed=before != after)
            elif source in {"clock/morning", "clock/evening"}:
                slot = source.split("/")[1]
                if now.weekday() < 5 and stamp >= verification.window(now.date(), slot)[1]:
                    proposals = []
                    with redirect_stdout(sys.stderr):
                        briefing.deliver(db, slot, now, lambda key, card: proposals.append(json.loads(card)) or key)
                    if proposals:
                        outcome.update(observed_action="briefing_proposed", proposed_message=proposals[0],
                                       disposition="new_alert")
            elif source == "devlog/card":
                row = dict(chat_id=notify.GROUP, sender=dict(sender_type="app", id=notify.SOURCE),
                           msg_type="interactive", content=text, create_time=stamp,
                           message_position=line_number, message_id=event_id)
                proposals = []
                def unavailable():
                    raise OSError("live version reader unavailable in replay")
                notify.reconcile(db, [row], now.replace(tzinfo=notify.TZ).timestamp(),
                                 send=lambda key, card: proposals.append(("new_alert", json.loads(card))) or key,
                                 edit=lambda _, card: proposals.append(("update_existing", json.loads(card))),
                                 render=lambda event: notify.describe(event, read=unavailable))
                if proposals:
                    disposition, message = proposals[-1]
                    outcome.update(observed_action="card_proposed", proposed_message=message, disposition=disposition)
                outcome["evidence"]["synthetic_card_envelope"] = True
            elif candidate and (source in {"G1", "G2"} or source.startswith("fact/")):
                shadow.assess(cases, outcome, now, text)
            else:
                event = notify.card({"msg_type": "text", "content": text}, now.timestamp())
                outcome["evidence"]["release_card_accepted"] = event is not None
                if source in {"G1", "G2"}:
                    outcome["capability_gap"] = "OpenClaw group or mention handling unverified; no authenticated devlog card"
                else:
                    outcome["capability_gap"] = "no baseline input for independent facts or tools"
            seen.setdefault(identity, (line_number, item))
            last_now = max(last_now, now)
            print(json.dumps(outcome, ensure_ascii=False))


if __name__ == "__main__":
    replay()
