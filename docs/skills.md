# Skills

Skills are markdown files (`SKILL.md` inside a subdirectory) that teach pi how
to perform specific tasks. Barnaby enables no skills by default.

## Bundled skills

| Skill | What it does | Needs |
|---|---|---|
| `calendar` | Reads, adds, changes, and cancels CalDAV events in local time (`TZ`) | `CALDAV_URL`, `CALDAV_USERNAME`, `CALDAV_PASSWORD` |
| `image` | Generates or edits images | `OPENROUTER_API_KEY` |
| `transcribe` | Transcribes voice messages and audio attachments | `OPENROUTER_API_KEY` |
| `sports-scores` | Scores, schedules, standings, and rankings from ESPN (`TZ`) | `OPENROUTER_API_KEY` (for team search) |
| `sports-monitor` | Watches a live game for score changes, thresholds, or final results | `sports-scores` skill and `reminders` extension |
| `weather` | Current conditions, forecasts, precipitation, AQI, and alerts (Tomorrow.io, PurpleAir) | `TOMORROWIO_API_KEY`; optional `WEATHER_HOME` (`lat,lon`) |
| `web-search` | Web, news, image, video, and podcast search via Kagi | `KAGI_KEY` |

For `sports-scores`, if a team nickname is ambiguous (like "Ducks" for Oregon
vs. Anaheim), mention your preferred teams in `SOUL.md`.

## Enabling skills

### NixOS module

Set a bundled skill to `true` (which also adds its runtime packages to the
service's `PATH`), `false` to disable, or a directory path for a custom skill:

```nix
services.barnaby.instances.barnaby.skills = {
  image = true;
  my-custom-skill = ./skills/my-custom-skill;
};
```

### Standalone

Point `BARNABY_PI_SKILLS_DIR` at a directory whose subdirectories each contain a
`SKILL.md`:

```text
BARNABY_PI_SKILLS_DIR=/path/to/skills-directory
```

## Writing a skill

Create a directory with a `SKILL.md`:

```markdown
---
name: my-skill
description: What this skill does and when to use it
metadata:
  requires-env: API_URL,API_KEY
---

Instructions for the agent on how to use this skill...
```

`metadata.requires-env` is an optional comma-separated list of environment
variables. At startup, Barnaby logs a warning and skips the skill (for both pi
and MCP) if any listed variable is unset or empty.
