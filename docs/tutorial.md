# Tutorial: NixOS deployment with Matrix

This walkthrough sets up Barnaby as a Matrix bot on NixOS using the included
module, which runs each instance inside a systemd-nspawn container.

## 1. Add the flake inputs

```nix
# flake.nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    barnaby.url = "github:pkulak/barnaby";
    barnaby.inputs.nixpkgs.follows = "nixpkgs";

    # pi coding agent
    llm-agents.url = "github:numtide/llm-agents.nix";
    llm-agents.inputs.nixpkgs.follows = "nixpkgs";
  };
}
```

## 2. Create a Matrix account for the bot

Register a Matrix account for the bot on your homeserver. You'll need the
homeserver URL, the bot's full user ID (e.g. `@mybot:matrix.org`), and an access
token.

To get an access token with `curl`:

```bash
curl -s -X POST https://matrix.org/_matrix/client/v3/login \
  -d '{"type":"m.login.password","user":"mybot","password":"..."}' \
  | jq -r '.access_token'
```

## 3. Configure the bot

```nix
# configuration.nix
{ self, pkgs, ... }:
{
  imports = [
    self.inputs.barnaby.nixosModules.default
  ];

  services.barnaby.instances.barnaby = {
    enable = true;
    piPackage = self.inputs.llm-agents.packages.${pkgs.stdenv.hostPlatform.system}.pi;

    environment = {
      BARNABY_MATRIX_HOMESERVER = "https://matrix.org";
      BARNABY_PI_PROVIDER = "anthropic";
      BARNABY_PI_MODEL = "claude-sonnet-4-6";

      # Restrict access to specific Matrix users (optional; empty allows all)
      BARNABY_ALLOWED_USERS = "@alice:matrix.org,@bob:matrix.org";

      # Optional: default room for reminders/triggers; also enables joining
      # all allowed invited rooms instead of only the first one.
      # BARNABY_MATRIX_ROOM_ID = "!your-room-id:matrix.org";
    };

    # Extra packages available to the agent inside the container
    extraPackages = with pkgs; [
      curl jq ripgrep fd git python3 w3m
    ];
  };
}
```

## 4. Provide secrets

Pass secrets via environment files so they stay out of the Nix store. Create a
file (e.g. `/run/secrets/barnaby-env`) containing:

```text
BARNABY_MATRIX_ACCESS_TOKEN=syt_...
BARNABY_MATRIX_USER_ID=@mybot:matrix.org
ANTHROPIC_API_KEY=sk-...
```

Reference it in your instance config:

```nix
services.barnaby.instances.barnaby.environmentFiles = [
  /run/secrets/barnaby-env
];
```

If you have a Claude Pro/Max subscription and prefer OAuth over an API key,
omit `ANTHROPIC_API_KEY` and log in after deploying:

```bash
sudo barnaby-pi auth login
```

Open the URL pi prints in any browser, log in, and paste the redirect URL back
into the terminal.

## 5. Deploy and verify

After rebuilding NixOS:

```bash
# Check the container is running
machinectl list

# Follow the bot logs
journalctl -M barnaby -u barnaby -f

# Interactive pi shell inside the container
sudo barnaby-pi
```

Invite the bot to a Matrix room or send it a DM and verify it responds.

## 6. Optional: skills, extensions, and personality

Add skills, extensions, and a custom system prompt (`SOUL.md`):

```nix
services.barnaby.instances.barnaby = {
  skills = {
    weather = true;
    my-skill = ./skills/my-skill;
  };

  extensions.reminders = true;

  environment.BARNABY_SOUL_FILE = "${./soul.md}";
};
```

See [Configuration](configuration.md) for all options, [Skills](skills.md) and
[Extensions](extensions.md) for capabilities, and
[Home Assistant voice assistant](voice-assistant.md) to add voice support.
