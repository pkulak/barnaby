import io
import json
import unittest
from unittest.mock import patch

import group_trigger as trigger
import requests

STATE = {"history": [], "message": {"from": "Alice", "text": "What about Sunday?"}}


def score(p):
    return {"answers": {"respond": {"noul": p}}}


def verdict(value):
    return {"choices": [{"message": {"content": json.dumps({"respond": value})}}]}


class GroupTriggerTest(unittest.TestCase):
    def decide(self, *responses):
        with (
            patch("sys.stdin", io.StringIO(json.dumps(STATE))),
            patch.object(trigger, "post", side_effect=responses) as post,
        ):
            code = trigger.main()
            return code, post.call_args_list

    def test_confident_scores_skip_judge(self):
        for p, expected in [(0.19, 1), (0.8, 0)]:
            code, calls = self.decide(score(p))
            self.assertEqual(code, expected)
            self.assertEqual(len(calls), 1)

    def test_judge_can_overrule_jev_in_either_direction(self):
        for p, decision in [(0.2, True), (0.79, False)]:
            code, calls = self.decide(score(p), verdict(decision))
            self.assertEqual(code, 0 if decision else 1)
            path, body, _ = calls[1].args
            self.assertEqual(path, "v1/chat/completions")
            self.assertEqual(body["max_tokens"], 512)
            self.assertEqual(json.loads(body["messages"][1]["content"]), STATE)

    def test_failed_judge_uses_jev_threshold(self):
        for failure in (requests.Timeout(), verdict("false")):
            self.assertEqual(self.decide(score(0.59), failure)[0], 1)
            self.assertEqual(self.decide(score(0.6), failure)[0], 0)
