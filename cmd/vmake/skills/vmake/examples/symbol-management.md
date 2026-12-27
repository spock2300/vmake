# Symbol Management

Control exported ELF symbols across five layers to prevent duplicate-symbol collisions, accidental ABI leaks, and `--whole-archive` namespace pollution:

| Layer | Mechanism | API / CLI |
|-------|-----------|-----------|
| 1. Default hidden | `-fvisibility=hidden` (+ C++ `-fvisibility-inlines-hidden`) on this package only | `ctx.SetDefaultVisibilityHidden()` in `OnConfig` / `ctx.When` |
| 2. Version script | Linker export whitelist on ELF `TargetShared` / `TargetBinary` | `t.SetVersionScript("export.map")` |
| 3. Link policy | Strip absorbed `.a` globals & bind internal symbols statically (ELF) | `t.AddExcludeLibs("libhelper")`, `t.SetSymbolBinding("static")` |
| 4. Symbol audit | `nm -D` audit of active local ELF outputs (duplicates, `_Z*`, reserved, map violations) | `vmake check-symbols [--strict]` |
| 5. Prefix isolation | Post-link `objcopy --prefix-symbols=` on vendored C targets | `t.SetSymbolPrefix("vendor_")` |

## Complete Library Example (Layers 1–4)

`build.go`:

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetDefaultVisibilityHidden() // Layer 1: affects this package only
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("helper").
			SetKind(api.TargetStatic).
			AddFiles("src/helper.c")

		ctx.Target("libfoo").
			SetKind(api.TargetShared).
			AddFiles("src/foo.c").
			AddPublicIncludes("include").
			AddDeps("helper").
			AddExcludeLibs("libhelper").    // Layer 3: match archive basename minus .a ("libhelper" or "ALL")
			SetVersionScript("export.map"). // Layer 2: RecipeDir()-relative path
			SetSymbolBinding("static")      // Layer 3: -Bsymbolic ("static-functions" -> -Bsymbolic-functions)
	})
}
```

`include/foo.h` & `export.map`:

```c
#define FOO_EXPORT __attribute__((visibility("default")))
FOO_EXPORT int foo_api(int x);
```

```text
V_1_0 {
    global:
        foo_api;
    local:
        *;
};
```

Build and audit in CI:

```bash
vmake build && vmake check-symbols --strict
```

## Layer 5: Prefixing Vendored Third-Party C Archives

```go
package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("linenoise").
			SetKind(api.TargetStatic).
			AddFiles("vendor/linenoise/*.c").
			SetSymbolPrefix("ln_") // post-link objcopy --prefix-symbols=ln_
	})
}
```

## Key Rules & Caveats

- **Package isolation**: `SetDefaultVisibilityHidden()` rotates only the declaring package's `BuildKey` and propagates into `act.MergedCFlags()` / `act.CMakeConfigure()` without forcing `-fvisibility=hidden` onto dependency packages.
- **ELF vs PE/Mach-O**: `SetVersionScript`, `AddExcludeLibs`, and `SetSymbolBinding` are ELF-only (`TargetShared`/`TargetBinary`) and fail on PE/Mach-O links. `SetSymbolPrefix` and `SetKeepGlobalSymbols` require `objcopy` on the selected toolchain.
- **GNU ld & version-script audit rules**:
  - When linking `.a` by path, `--exclude-libs` matches the archive filename minus `.a` (`"libhelper"`, not `"helper"`).
  - Use `/* ... */` comments in `export.map` (GNU ld rejects `//`, while VMake's audit parser does not strip `#` lines and compares wildcards other than `local: *;` literally).
  - `vmake check-symbols` scans built local targets in the active non-test closure (`missing-artifact` is an error; PE/Mach-O and static/no-`SHT_DYNSYM` ELFs report `info` `not-applicable` and pass `--strict`).

## See Also

- `references/advanced-build.md` — Symbol Management & `SetKeepGlobalSymbols`
- `references/gotchas.md` — `--start-group` / `--whole-archive` binary archive linking
- Fixtures: `test_data/22_version_script`, `test_data/23_link_strategy`, `test_data/24_symbol_prefix`
