---
name: sports-monitor
description: Watch a game for score changes, a score threshold, or the final result.
---

# Sports Monitor

Poll every 3 minutes. For score updates, report each change you observe and the final result. For a threshold or final-only request, send one alert and stop.

## Creating a monitor

1. Resolve the team with the `sports-scores` skill. Read the scoreboard now (see below). If the game is over or the requested threshold is already met, report it now and don't schedule a reminder.
2. For score updates, use today's event to set the initial `state` on `remind_cron`. For example, if the requested team leads 10–7, use `{"game_id":"401874426","ours":"10","theirs":"7"}`. Identify the requested team by `team-id`, not by home/away order. Use `"0"` for each score before kickoff. If you can't identify the game, ask which game to watch. Omit `state` for threshold and final-only requests.
3. Call `remind_cron` once with `cron` set to `*/3 * * * *`, `timezone` to `UTC`, and `end_at` to six hours from now (`date -d '+6 hours' --iso-8601=seconds`). Use this prompt, substituting the team's details, the requested condition (e.g. `score changes`, `down by less than 8`, or `final result`), and the exact room ID from the message:

```text
Sports monitor. Follow the sports-monitor skill.
Team: TEAM_NAME (SPORT/LEAGUE/TEAM_ID)
Notify when: CONDITION
Begin each notification with <send-to>ROOM_ID</send-to>. Otherwise output exactly NO_REPLY.
```

Confirm the condition. For score updates, mention that multiple changes between polls can appear as one update.

## Running a poll

Read the scoreboard. For score updates, match the event by `State.game_id` from the trigger. For other requests, use today's event (`relativeDateLocal == "today"`). Identify our team by `team-id`. Use the first matching rule:

1. **Final** (`status.completed` or `status.state == "post"`): cancel the series and report the final result, even if the score hasn't changed. Don't send a separate score update.
2. **No matching live event** (`status.state != "in"`) or missing scores: output exactly `NO_REPLY`.
3. **Score updates**: compare both scores with `State.ours` and `State.theirs`. If neither changed, output exactly `NO_REPLY`. Otherwise call `remind_update_state` with `id` set to the trigger's `Series ID` and `state` set to the whole object with the same `game_id` and both new scores. Report the score and clock. Leave the series running.
4. **Threshold met**: cancel the series and report the score and clock. For “down by less than N,” use `our_score - opponent_score > -N`. Tied or ahead counts.
5. Otherwise output exactly `NO_REPLY`.

To cancel, call `remind_cancel` with the trigger's `Series ID` as `id` and `recurring=true` before returning the reply. If the series is already gone, output exactly `NO_REPLY`.

Begin each notification with the routing tag from the prompt. Use `status.detail` for the clock.

```text
<send-to>ROOM_ID</send-to>
Fire trail Valkyries 61–55 (down 6) — 9.4 - 3rd Quarter.
```

```text
<send-to>ROOM_ID</send-to>
Final: Fire 66–82 Golden State Valkyries — Fire loss by 16.
```

## Reading the scoreboard

```bash
cd "$BARNABY_PI_SKILLS_DIR/sports-scores" && python3 scripts/sports_scores.py scoreboard \
  --sport SPORT --league LEAGUE --team-id TEAM_ID
```

Each item in `events[]` has an `id`, `status`, and `competitors[]` with `id`, `displayName`, `score`, and `homeAway`.
