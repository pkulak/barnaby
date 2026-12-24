# One Barnaby agent, apart from how it runs: the options every deployment
# shares, and `build`, the environment, packages, and files a runner puts
# together. The NixOS module runs it in a container; `lib.evalAgent` in the
# flake evaluates it on its own, to package it some other way.
{ self }:
{
  config,
  lib,
  pkgs,
  name,
  ...
}:
let
  jsonFormat = pkgs.formats.json { };
  inherit (config) stateDir;

  # Resolve extension values: `true` means use the corresponding
  # extension package from the barnaby flake, a path is used as-is.
  resolvedExtensions =
    lib.mapAttrs (
      ename: value:
      if value == true then
        self.packages.${pkgs.stdenv.hostPlatform.system}."extension-${ename}"
      else
        value
    ) (lib.filterAttrs (_: v: v != false) config.extensions)
    // lib.optionalAttrs config.memory.enable { memory-index = "${../extensions/memory-index}"; };

  memoryModel =
    if config.memory.model != null then
      config.memory.model
    else
      "${config.environment.BARNABY_PI_PROVIDER}/${config.environment.BARNABY_PI_MODEL}";

  # Generate a settings.json for pi that lists declared extensions.
  # Linked into PI_CODING_AGENT_DIR so pi auto-discovers them.
  piSettingsJson = jsonFormat.generate "pi-settings-${name}.json" (
    config.piSettings // { extensions = lib.attrValues resolvedExtensions; }
  );

  piModelsJson = jsonFormat.generate "pi-models-${name}.json" config.piModels;

  enabledSkills = lib.filterAttrs (_: v: v != false) config.skills;

  skillsDir = pkgs.linkFarm "barnaby-skills-${name}" (
    lib.mapAttrsToList (sname: value: {
      name = sname;
      path = if value == true then ../skills + "/${sname}" else value;
    }) enabledSkills
  );

  # Packages the bundled skills run. They go last on the service's PATH,
  # so anything in extraPackages (a Python with more modules, say) wins.
  bundledSkillPackages = {
    calendar = [ (pkgs.python3.withPackages (ps: [ ps.caldav ])) ];
    image = [ (pkgs.python3.withPackages (ps: [ ps.requests ])) ];
    transcribe = [
      pkgs.curl
      pkgs.jq
    ];
    sports-scores = [ pkgs.python3 ];
    weather = [ pkgs.python3 ];
    web-search = [ pkgs.python3 ];
  };

  skillPackages = lib.concatLists (
    lib.mapAttrsToList (sname: _: bundledSkillPackages.${sname} or [ ]) (
      lib.filterAttrs (_: v: v == true) config.skills
    )
  );
in
{
  options = {
    stateDir = lib.mkOption {
      type = lib.types.str;
      default = "/var/lib/${name}";
      description = "The agent's home, where it keeps its sessions, database, and settings.";
    };

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.barnaby;
      defaultText = lib.literalExpression "barnaby.packages.\${system}.barnaby";
      description = "The barnaby package to use.";
    };

    piPackage = lib.mkOption {
      type = lib.types.package;
      description = "The pi coding agent package. Required — typically from llm-agents.nix or similar.";
      example = lib.literalExpression "llm-agents.packages.\${system}.pi";
    };

    skills = lib.mkOption {
      type = lib.types.attrsOf (lib.types.either lib.types.bool lib.types.path);
      default = { };
      description = ''
        Skills to make available to pi, keyed by name. Each value can be:
        - `true` to enable a skill shipped with barnaby (from its
          `skills` directory), along with the packages it needs
        - `false` to explicitly disable a skill
        - A path to a directory containing a SKILL.md file

        All skills are assembled into a single directory and passed via
        BARNABY_PI_SKILLS_DIR.

        Bundled skills: `calendar`, `image`, `transcribe`, `sports-scores`,
        `sports-monitor`, `weather`, and `web-search`. See docs/skills.md for what each one needs.
      '';
      example = lib.literalExpression ''
        {
          image = true;
          my-custom-skill = ./my-custom-skill;
          kagi-search = "''${pkgs.fetchFromGitHub { owner = "someone"; repo = "pi-skills"; rev = "main"; hash = "..."; }}/kagi-search";
        }
      '';
    };

    extensions = lib.mkOption {
      type = lib.types.attrsOf (lib.types.either lib.types.bool lib.types.path);
      default = { };
      description = ''
        Pi extension files or directories to make available, keyed by
        name. Each value can be:
        - `true` to enable a packaged extension shipped with barnaby
          (resolved from the flake's `extension-''${name}` package output)
        - `false` to explicitly disable an extension
        - A path to a .ts file or directory containing an index.ts

        All enabled extensions are written into a generated settings.json
        that pi reads from PI_CODING_AGENT_DIR.

        `strip-pi-prompt` removes Pi’s coding assistant introduction, tool
        summary and developer documentation by default.

        Bundled extension: `reminders` (remind_at/list/cancel tools backed
        by barnaby.db).
      '';
      example = lib.literalExpression ''
        {
          # Enable the bundled reminders extension
          reminders = true;
          # Custom extension from a local path
          my-ext = ./extensions/my-ext.ts;
        }
      '';
    };

    piSettings = lib.mkOption {
      type = jsonFormat.type;
      default = { };
      description = ''
        Extra keys to include in the generated pi settings.json.
        The `extensions` key is automatically populated from the
        `extensions` option and should not be set here.
      '';
      example = lib.literalExpression ''
        {
          packages = [ "npm:@foo/bar@1.0.0" ];
          compaction = { enabled = true; };
        }
      '';
    };

    piModels = lib.mkOption {
      type = jsonFormat.type;
      default = { };
      description = ''
        Contents of pi's models.json. Use this to add custom
        providers or override properties of built-in models via
        `modelOverrides` — most commonly `contextWindow` when the
        configured API tier is narrower than pi's published value
        (e.g. Anthropic's long-context requires separate usage
        credits). Without the override pi's auto-compaction never
        triggers and every turn bounces off a 429.
      '';
      example = lib.literalExpression ''
        {
          providers.anthropic.modelOverrides."claude-sonnet-4-6".contextWindow = 200000;
        }
      '';
    };

    extraPackages = lib.mkOption {
      type = lib.types.listOf lib.types.package;
      default = [ ];
      description = "Extra packages on the agent's PATH. The NixOS module also installs them in the container.";
      example = lib.literalExpression "[ pkgs.curl pkgs.jq ]";
    };

    memory = {
      enable = lib.mkEnableOption ''
        long-term memory. Every night at 03:00, up to 10 sessions that have
        been idle for 3 days become markdown notes in `~/memory`, and their
        raw transcripts are compressed into `~/session-archive`. The agent's
        prompt gets instructions for searching the notes, and chat runs get
        their index. With memory off, Barnaby keeps only the latest chat
        and voice transcripts and deletes older ones on startup'';

      model = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        description = ''
          The pi model that writes the notes, as `provider/id` with an
          optional `:thinking` suffix. Null uses the chat model.
        '';
        example = "openrouter/anthropic/claude-sonnet-4.5:medium";
      };
    };

    environment = lib.mkOption {
      type = lib.types.submodule {
        freeformType = lib.types.attrsOf lib.types.str;

        options = {
          BARNABY_MATRIX_HOMESERVER = lib.mkOption {
            type = lib.types.str;
            default = "";
            description = "Matrix homeserver URL. Required.";
            example = "https://matrix.example.com";
          };

          BARNABY_MATRIX_DEVICE_ID = lib.mkOption {
            type = lib.types.str;
            default = "";
            description = "Matrix device ID.";
          };

          BARNABY_PI_PROVIDER = lib.mkOption {
            type = lib.types.str;
            default = "anthropic";
            description = "LLM provider for pi (anthropic, openai, google, etc.).";
          };

          BARNABY_PI_MODEL = lib.mkOption {
            type = lib.types.str;
            default = "claude-opus-4-6";
            description = "Model ID for the chat pi session.";
          };

          BARNABY_BACKGROUND_PI_PROVIDER = lib.mkOption {
            type = lib.types.str;
            default = "";
            description = "Optional provider override for the background pi session.";
          };

          BARNABY_BACKGROUND_PI_MODEL = lib.mkOption {
            type = lib.types.str;
            default = "";
            description = "Optional model override for reminders and external triggers.";
          };

          BARNABY_BACKGROUND_FALLBACK_PI_PROVIDER = lib.mkOption {
            type = lib.types.str;
            default = "";
            description = "Provider for the background fallback model. Defaults to the background provider.";
          };

          BARNABY_BACKGROUND_FALLBACK_PI_MODEL = lib.mkOption {
            type = lib.types.str;
            default = "";
            description = "Optional model that finishes background runs after a provider error.";
          };

          BARNABY_BACKGROUND_FALLBACK_COOLDOWN = lib.mkOption {
            type = lib.types.str;
            default = "1h";
            description = "How long background runs stay on the fallback model after a failure.";
          };

          BARNABY_PI_SESSION_DIR = lib.mkOption {
            type = lib.types.str;
            default = "${stateDir}/sessions";
            description = "Directory for pi session storage.";
          };

          BARNABY_PI_IDLE_TIMEOUT = lib.mkOption {
            type = lib.types.str;
            default = "30m";
            description = "Idle timeout for pi processes (Go duration format, e.g. 30m, 1h).";
          };

          BARNABY_PI_WORKING_DIR = lib.mkOption {
            type = lib.types.str;
            default = stateDir;
            description = "Working directory for pi subprocesses.";
          };

          BARNABY_PI_SKILLS_DIR = lib.mkOption {
            type = lib.types.str;
            # A short, stable link to skillsDir: pi lists every skill's path in
            # the system prompt, and store paths cost many tokens and change
            # with each deploy.
            default = "${stateDir}/skills";
            description = "Directory to scan for skill subdirectories (each must contain SKILL.md). By default a link to the skills from the `skills` option.";
          };

          BARNABY_SOUL_FILE = lib.mkOption {
            type = lib.types.str;
            default = "";
            description = "Path to a file containing the system prompt. Empty uses the built-in SOUL.md.";
          };

          PI_CODING_AGENT_DIR = lib.mkOption {
            type = lib.types.str;
            default = "${stateDir}/pi-agent";
            description = "Directory where pi stores its agent configuration and data.";
          };

          BARNABY_LOG_LEVEL = lib.mkOption {
            type = lib.types.enum [
              "debug"
              "info"
              "warn"
              "error"
            ];
            default = "info";
            description = "Log verbosity. Set to 'debug' to log full conversation content.";
          };
        };
      };
      default = { };
      description = ''
        Environment variables passed to the barnaby service.
        Known options have defaults and descriptions. Extra variables
        (e.g. provider-specific settings) can be added freely.
      '';
    };

    assertions = lib.mkOption {
      type = lib.types.listOf lib.types.unspecified;
      internal = true;
      default = [ ];
      description = "Checks on the configuration, as in NixOS: each an `assertion` and a `message`.";
    };

    build = lib.mkOption {
      type = lib.types.lazyAttrsOf lib.types.unspecified;
      internal = true;
      description = "What a runner needs to start the agent. See the definition below.";
    };
  };

  config = {
    extensions.strip-pi-prompt = lib.mkDefault ../extensions/strip-pi-prompt.ts;

    assertions = [
      {
        assertion = config.environment.BARNABY_MATRIX_HOMESERVER != "";
        message = "BARNABY_MATRIX_HOMESERVER is required.";
      }
    ]
    ++ lib.mapAttrsToList (sname: _: {
      assertion = builtins.pathExists (../skills + "/${sname}");
      message = "barnaby has no bundled skill named ${sname}.";
    }) (lib.filterAttrs (_: v: v == true) config.skills)
    ++ lib.optional ((config.skills.sports-monitor or false) == true) {
      assertion = enabledSkills ? sports-scores && (config.extensions.reminders or false) != false;
      message = "the sports-monitor skill needs the sports-scores skill and the reminders extension.";
    };

    build = {
      # The agent's environment, apart from secrets.
      environment = {
        HOME = stateDir;
        BARNABY_PI_EPHEMERAL = lib.boolToString (!config.memory.enable);
      }
      // lib.filterAttrs (_: v: v != "") config.environment;

      # Its PATH.
      path = [
        config.package
        config.piPackage
        pkgs.bash
        pkgs.coreutils
        pkgs.ffmpeg-headless
      ]
      ++ config.extraPackages
      ++ skillPackages;

      # Generated files to link into the state directory before it starts.
      links = [
        {
          target = "${config.environment.PI_CODING_AGENT_DIR}/settings.json";
          source = piSettingsJson;
        }
        # A short, stable path for BARNABY_PI_SKILLS_DIR.
        {
          target = "${stateDir}/skills";
          source = skillsDir;
        }
      ]
      ++ lib.optional (config.piModels != { }) {
        target = "${config.environment.PI_CODING_AGENT_DIR}/models.json";
        source = piModelsJson;
      };

      # The nightly job that turns idle sessions into notes in ~/memory, with
      # the agent's environment, when memory.enable is set.
      memory = {
        path = [
          config.piPackage
          pkgs.zstd
        ];
        command = [
          "${pkgs.python3}/bin/python3"
          "${../memory}/session-compact.py"
          "--source"
          "${name}:chat:${config.environment.BARNABY_PI_SESSION_DIR}:${stateDir}/memory"
          "--archive"
          "${stateDir}/session-archive"
          "--state"
          "${stateDir}/session-compact"
          "--model"
          memoryModel
          "run"
          "--limit"
          "10"
        ];
      };
    };
  };
}
