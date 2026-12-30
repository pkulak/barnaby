{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.barnaby;

  # Each instance's container is named after it.
  stateDirOf = name: "/var/lib/${name}";

  mkInstanceOptions =
    name:
    let
      stateDir = stateDirOf name;
    in
    {
      environmentFiles = lib.mkOption {
        type = lib.types.listOf lib.types.path;
        default = [ ];
        description = ''
          List of environment files containing secrets (on the host).
          Bind-mounted read-only into the container.
          Must define at minimum (across all files):
          - BARNABY_MATRIX_ACCESS_TOKEN
          - BARNABY_MATRIX_USER_ID
          - OPENROUTER_API_KEY (or the appropriate key for your provider)
        '';
      };

      credentialFiles = lib.mkOption {
        type = lib.types.attrsOf lib.types.path;
        default = { };
        description = ''
          Credential files to pass into the container via systemd-nspawn's
          --load-credential. Keys are credential names, values are host paths.
          Inside the container, the barnaby service imports them via
          ImportCredential and they are available under
          $CREDENTIALS_DIRECTORY/<name>.
        '';
        example = lib.literalExpression ''
          { "custom-secret" = /run/secrets/custom-secret; }
        '';
      };

      extraBindMounts = lib.mkOption {
        type = lib.types.attrsOf (
          lib.types.submodule {
            options = {
              hostPath = lib.mkOption { type = lib.types.str; };
              isReadOnly = lib.mkOption {
                type = lib.types.bool;
                default = false;
              };
            };
          }
        );
        default = { };
        description = "Additional bind mounts into the container.";
      };

      memory.directory = lib.mkOption {
        type = lib.types.str;
        default = "${stateDir}/memory";
        description = ''
          Host directory for the notes. The agent always sees it at
          `~/memory`. A directory outside the state directory must already
          exist and be writable by the container's `barnaby` user.
        '';
      };
    };

  # The agent's own options come from agent.nix; these add the container.
  instanceModule =
    { name, ... }:
    {
      imports = [ (lib.modules.importApply ./agent.nix { inherit self; }) ];

      options = {
        enable = lib.mkEnableOption "Barnaby messaging bot instance '${name}'";
      }
      // mkInstanceOptions name;

      config = {
        _module.args.pkgs = pkgs;
        # The container bind-mounts it from the host, so it can't move.
        stateDir = stateDirOf name;
      };
    };

  enabledInstances = lib.filterAttrs (_: i: i.enable) cfg.instances;

  mkInstanceConfig =
    name: icfg:
    let
      barnabyPkg = icfg.package;

      containerName = name;
      stateDir = stateDirOf name;
      agent = icfg.build;

      # Inside the container, notes are always at ~/memory.
      memoryDir = "${stateDir}/memory";

      serviceEnvironmentFiles = lib.imap0 (
        i: _: "/run/secrets/${containerName}-envfile-${toString i}"
      ) icfg.environmentFiles;

      # Host-side wrapper to interact with pi inside the container as the barnaby user.
      barnabyPi = pkgs.writeShellScriptBin "${containerName}-pi" ''
        exec machinectl shell barnaby@${containerName} \
          /run/current-system/sw/bin/env \
            HOME=${stateDir} \
            PI_CODING_AGENT_DIR=${icfg.environment.PI_CODING_AGENT_DIR} \
          ${lib.getExe icfg.piPackage} "$@"
      '';

    in
    {
      assertions = map (
        a: a // { message = "services.barnaby (${name}): ${a.message}"; }
      ) icfg.assertions;

      systemPackages = [ barnabyPi ];

      # The barnaby user only exists inside the container, not on the host,
      # so we cannot reference it in host-side tmpfiles rules (systemd-tmpfiles
      # would fail to resolve the name and skip the rule, leaving the bind
      # mount source missing). Create the directory as root here; the
      # container's own tmpfiles rules fix up ownership from the inside
      # where the barnaby UID is known.
      tmpfilesRules = [
        "d ${stateDir} 0750 - - -"
      ];

      containerPreStart = ''
        ${pkgs.systemd}/bin/busctl call org.freedesktop.machine1 \
          /org/freedesktop/machine1 \
          org.freedesktop.machine1.Manager \
          UnregisterMachine s ${containerName} 2>/dev/null || true
      '';

      container = {
        autoStart = true;
        privateNetwork = false;

        bindMounts = {
          "${stateDir}" = {
            hostPath = stateDir;
            isReadOnly = false;
          };
        }
        // lib.listToAttrs (
          lib.imap0 (i: path: {
            name = "/run/secrets/${containerName}-envfile-${toString i}";
            value = {
              hostPath = toString path;
              isReadOnly = true;
            };
          }) icfg.environmentFiles
        )
        // lib.optionalAttrs (icfg.memory.enable && icfg.memory.directory != memoryDir) {
          ${memoryDir} = {
            hostPath = icfg.memory.directory;
            isReadOnly = false;
          };
        }
        // icfg.extraBindMounts;

        extraFlags = lib.mapAttrsToList (
          cname: path: "--load-credential=${cname}:${toString path}"
        ) icfg.credentialFiles;

        config =
          { ... }:
          {
            system.stateVersion = "25.05";

            users.users.barnaby = {
              isSystemUser = true;
              group = "barnaby";
              home = stateDir;
            };
            users.groups.barnaby = { };

            # Place the generated settings.json into PI_CODING_AGENT_DIR
            # so pi discovers declared extensions and packages.
            systemd.tmpfiles.rules = [
              # Fix up ownership of the bind-mounted state dir. The host side
              # created it as root because the barnaby user does not exist
              # there; inside the container we know the UID and can chown it.
              "d ${stateDir} 0750 barnaby barnaby -"
              "d ${icfg.environment.PI_CODING_AGENT_DIR} 0750 barnaby barnaby -"
            ]
            ++ map (link: "L+ ${link.target} - - - - ${link.source}") agent.links
            ++ lib.optional (
              icfg.memory.enable && icfg.memory.directory == memoryDir
            ) "d ${memoryDir} 0750 barnaby barnaby -";

            systemd.services.barnaby = {
              description = "Barnaby Matrix Bot (${name})";
              wantedBy = [ "multi-user.target" ];
              after = [ "network-online.target" ];
              wants = [ "network-online.target" ];

              inherit (agent) path environment;

              serviceConfig = {
                EnvironmentFile = serviceEnvironmentFiles;
                ImportCredential = lib.attrNames icfg.credentialFiles;
                ExecStart = lib.getExe barnabyPkg;
                Restart = "on-failure";
                RestartSec = 10;
                User = "barnaby";
                Group = "barnaby";
                WorkingDirectory = stateDir;
                StateDirectory = containerName;
                StateDirectoryMode = "0750";
              };
            };

            systemd.services.barnaby-memory = lib.mkIf icfg.memory.enable {
              description = "Turn idle Barnaby sessions into memory notes (${name})";
              inherit (agent) environment;
              inherit (agent.memory) path;
              serviceConfig = {
                Type = "oneshot";
                EnvironmentFile = serviceEnvironmentFiles;
                ExecStart = lib.escapeShellArgs agent.memory.command;
                User = "barnaby";
                Group = "barnaby";
                WorkingDirectory = stateDir;
              };
            };

            systemd.timers.barnaby-memory = lib.mkIf icfg.memory.enable {
              wantedBy = [ "timers.target" ];
              timerConfig = {
                OnCalendar = "03:00";
                Persistent = true;
              };
            };

            environment.systemPackages = [
              barnabyPkg
              icfg.piPackage
            ]
            ++ icfg.extraPackages;
          };
      };

    };

  instanceConfigs = lib.mapAttrs mkInstanceConfig enabledInstances;
in
{
  options.services.barnaby.instances = lib.mkOption {
    type = lib.types.attrsOf (lib.types.submodule instanceModule);
    default = { };
    description = "Barnaby Matrix bot instances. Each instance runs in its own container.";
    example = lib.literalExpression ''
      {
        mybot = {
          enable = true;
          piPackage = llm-agents.packages.''${system}.pi;
          environment.BARNABY_MATRIX_HOMESERVER = "https://matrix.example.com";
        };
      }
    '';
  };

  # Aggregate host-level config from all instances.
  config = lib.mkIf (instanceConfigs != { }) {
    assertions = lib.concatLists (lib.mapAttrsToList (_: ic: ic.assertions) instanceConfigs);

    environment.systemPackages = lib.concatLists (
      lib.mapAttrsToList (_: ic: ic.systemPackages) instanceConfigs
    );

    systemd.tmpfiles.rules = lib.concatLists (
      lib.mapAttrsToList (_: ic: ic.tmpfilesRules) instanceConfigs
    );

    # Work around stale machined registration after unclean shutdown.
    systemd.services = lib.mapAttrs' (
      name: ic:
      lib.nameValuePair "container@${name}" {
        preStart = lib.mkBefore ic.containerPreStart;
      }
    ) instanceConfigs;

    containers = lib.mapAttrs (_: ic: ic.container) instanceConfigs;
  };
}
