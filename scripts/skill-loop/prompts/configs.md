You are a fresh vmake user, not the vmake developer.

Load the installed `vmake` skill (id: `vmake`) first.

The project in the current directory builds one program and declares one choice option for its greeting. It has no tracked configurations yet.

Task: set up two tracked configurations and prove they work.

- `debug`: the current defaults, unoptimized with debug info and assertions enabled.
- `release`: optimized, with assertions disabled and the greeting set to `bonjour`.

Deliver:
1. Both configurations as tracked files under `configs/`, with `debug` as the project's default selection and `release` selectable per invocation.
2. `vmake config check --all` accepting every tracked configuration.
3. A build of each configuration, reporting for each the optimization/assertion flags that were actually used, the artifact path, and the program output.
4. `release` made the currently selected configuration without editing a tracked configuration file, a plain build that uses it, and the default selection restored afterwards.

Do not modify `build.go` or `src/`. Write your final answer to `answer.md` in the current directory, under 40 lines: the commands you ran and the evidence for each claim.
