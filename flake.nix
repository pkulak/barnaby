{
  description = "Barnaby - Personal AI assistent connecting via Matrix";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

    treefmt-nix.url = "github:numtide/treefmt-nix";
    treefmt-nix.inputs.nixpkgs.follows = "nixpkgs";
  };

  outputs =
    {
      self,
      nixpkgs,
      treefmt-nix,
    }:
    let
      forAllSystems = nixpkgs.lib.genAttrs [
        "x86_64-linux"
        "aarch64-linux"
      ];
    in
    {
      packages = forAllSystems (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          barnaby = pkgs.callPackage ./nix/package.nix { };
          group-trigger = pkgs.writeShellScriptBin "group-trigger" ''
            exec ${pkgs.python3.withPackages (ps: [ ps.requests ])}/bin/python3 ${./examples/group_trigger.py}
          '';
          extension-reminders = pkgs.callPackage ./nix/extension-reminders.nix { };
          default = self.packages.${system}.barnaby;
        }
      );

      formatter = forAllSystems (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        (treefmt-nix.lib.evalModule pkgs ./nix/treefmt.nix).config.build.wrapper
      );

      devShells = forAllSystems (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.mkShell {
            inputsFrom = [ self.packages.${system}.barnaby ];
            packages = [
              pkgs.golangci-lint
              pkgs.sqlc
            ];
          };
        }
      );

      checks = forAllSystems (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          formatting = (treefmt-nix.lib.evalModule pkgs ./nix/treefmt.nix).config.build.check self;

          golangci-lint = self.packages.${system}.barnaby.overrideAttrs (old: {
            nativeBuildInputs = old.nativeBuildInputs ++ [ pkgs.golangci-lint ];
            outputs = [ "out" ];
            buildPhase = ''
              HOME=$TMPDIR
              golangci-lint run --build-tags goolm
            '';
            installPhase = ''
              touch $out
            '';
          });

          group-trigger =
            pkgs.runCommand "group-trigger-tests"
              { nativeBuildInputs = [ (pkgs.python3.withPackages (ps: [ ps.requests ])) ]; }
              ''
                cd ${./examples}
                python3 -B -m unittest -v test_group_trigger
                touch $out
              '';

          calendar =
            pkgs.runCommand "calendar-tests"
              { nativeBuildInputs = [ (pkgs.python3.withPackages (ps: [ ps.caldav ])) ]; }
              ''
                cd ${./skills/calendar/scripts}
                python3 -B -m unittest -v test_calendar_cli
                touch $out
              '';

          weather = pkgs.runCommand "weather-tests" { nativeBuildInputs = [ pkgs.python3 ]; } ''
            cd ${./skills/weather/scripts}
            python3 -B -m unittest -v test_weather
            touch $out
          '';
        }
      );

      nixosModules.default = nixpkgs.lib.modules.importApply ./nix/module.nix { inherit self; };

      # Evaluates one agent's configuration (nix/agent.nix) outside NixOS, to
      # package it some other way. Returns its config, where `build` has what
      # it takes to run it.
      lib.evalAgent =
        {
          pkgs,
          modules,
          name ? "barnaby",
        }:
        let
          inherit (nixpkgs) lib;
          agent =
            (lib.evalModules {
              modules = [
                (lib.modules.importApply ./nix/agent.nix { inherit self; })
                { _module.args = { inherit pkgs name; }; }
              ]
              ++ modules;
            }).config;
          failed = map (a: a.message) (lib.filter (a: !a.assertion) agent.assertions);
        in
        if failed == [ ] then
          agent
        else
          throw "\nFailed assertions:\n${lib.concatMapStrings (m: "- ${m}\n") failed}";
    };
}
