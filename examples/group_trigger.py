#!/usr/bin/env python3
"""Ask Jev whether the bot should reply, with a judge for ambiguous messages.

Requires requests and OPENROUTER_API_KEY. See docs/configuration.md#group-message-routing
for the input format and exit codes.
"""

import json
import os
import sys

import requests

NAME = os.environ.get("BARNABY_AGENT_NAME") or "Barnaby"

# The uncertainty range and fallback threshold are tuned for this Jev version.
MODEL = "typesafe/jev-1.14-20261014"
UNSURE = (0.2, 0.8)
THRESHOLD = 0.6
JUDGE_MODEL = "openai/gpt-6.2-sol"

QUESTION = {
    "type": "noul",
    "instructions": (
        f"{NAME} is an AI assistant in a group chat. "
        f"Should {NAME} respond to `message`? `history` holds earlier messages, "
        "oldest first; `ago` is how long before `message` each was sent, and "
        f"`is_bot` marks {NAME}'s own messages."
    ),
    "criteria": {
        "true": (
            f"The message speaks to {NAME} by name, or continues a recent exchange "
            f"with {NAME}, such as a follow-up, correction, or answer to {NAME}'s question."
        ),
        "false": (
            f"The message is between humans, talks about {NAME} rather than to it, "
            "uses the name with another meaning, or is unrelated to any recent "
            f"exchange with {NAME}."
        ),
    },
}


def post(path, body, timeout):
    response = requests.post(
        f"https://openrouter.ai/api/{path}",
        json=body,
        headers={"Authorization": f"Bearer {os.environ['OPENROUTER_API_KEY']}"},
        timeout=timeout,
    )
    response.raise_for_status()
    return response.json()


def probability(state):
    body = {"model": MODEL, "state": state, "questions": {"respond": QUESTION}}
    return post("alpha/decisions", body, 5)["answers"]["respond"]["noul"]


def judge(state):
    prompt = (
        QUESTION["instructions"]
        + "\n\nAnswer respond=true when: "
        + QUESTION["criteria"]["true"]
        + "\n\nAnswer respond=false when: "
        + QUESTION["criteria"]["false"]
    )
    body = {
        "model": JUDGE_MODEL,
        "messages": [
            {"role": "system", "content": prompt},
            {"role": "user", "content": json.dumps(state, ensure_ascii=False)},
        ],
        "response_format": {
            "type": "json_schema",
            "json_schema": {
                "name": "decision",
                "strict": True,
                "schema": {
                    "type": "object",
                    "properties": {"respond": {"type": "boolean"}},
                    "required": ["respond"],
                    "additionalProperties": False,
                },
            },
        },
        "reasoning": {"effort": "low"},
        # OpenRouter checks the maximum possible cost against the key's budget.
        "max_tokens": 512,
    }
    # Leave room for both calls within Barnaby's 10-second script timeout.
    result = post("v1/chat/completions", body, 4)
    decision = json.loads(result["choices"][0]["message"]["content"])["respond"]
    if not isinstance(decision, bool):
        raise TypeError("expected a boolean decision")
    return decision


def main():
    state = json.load(sys.stdin)
    p = probability(state)
    respond = p >= THRESHOLD
    log = f"p={p:.2f}"
    if UNSURE[0] <= p < UNSURE[1]:
        try:
            respond = judge(state)
            log += f" judge={respond}"
        except (
            requests.RequestException,
            ValueError,
            KeyError,
            IndexError,
            TypeError,
        ) as e:
            log += f" judge failed ({type(e).__name__}), T={THRESHOLD}"
    print(log)
    return 0 if respond else 1


if __name__ == "__main__":
    try:
        sys.exit(main())
    except Exception as e:  # noqa: BLE001
        # Uncaught exceptions exit 1, which means "skip"; errors must be distinct.
        print(f"error: {e}")
        sys.exit(2)
