package main

import (
	"runtime"
	"strconv"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("customer").
			SetDefault("default").
			SetDescription("Customer name for branding")

		ctx.GlobalOption("product").
			SetDefault("standard").
			SetValues("lite", "standard", "professional", "enterprise").
			SetDescription("Product edition")

		ctx.Option("debug").
			SetDefault(false).
			SetDescription("Enable debug mode").
			SetGroup("General")

		ctx.Option("verbose").
			SetDefault(false).
			SetDescription("Enable verbose output").
			SetGroup("General")

		ctx.Option("c++standard").
			SetDefault("c++17").
			SetValues("c++11", "c++14", "c++17", "c++20").
			SetDescription("C++ standard version").
			SetGroup("C++")

		ctx.Option("optimization").
			SetDefault("O2").
			SetValues("O0", "O1", "O2", "O3", "Os").
			SetDescription("Optimization level").
			SetGroup("General")

		ctx.Option("ssl").
			SetDefault(false).
			SetDescription("Enable SSL support").
			SetGroup("SSL")

		ctx.Option("ssl_version").
			SetDefault("1.1.1").
			SetDescription("SSL library version").
			SetGroup("SSL").
			SetShowIf(api.Enabled("ssl"))

		ctx.Option("thread_count").
			SetDefault(4).
			SetRange(1, 64).
			SetDescription("Number of worker threads").
			SetGroup("Performance")

		ctx.Option("shared_lib").
			SetDefault(false).
			SetDescription("Build as shared library").
			SetGroup("Build")

		ctx.Option("custom_prefix").
			SetDefault("/usr/local").
			SetDescription("Installation prefix").
			SetGroup("Installation")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		threads := ctx.Int("thread_count")
		prefix := ctx.String("custom_prefix")
		_ = ctx.String("c++standard")
		sslVersion := ctx.String("ssl_version")
		sonameFlag := "-Wl,-soname,libmylib.so"
		asNeededFlag := "-Wl,--as-needed"
		if runtime.GOOS == "darwin" {
			sonameFlag = ""
			asNeededFlag = ""
		}

		coreObj := ctx.Target("core_obj").
			SetKind(api.TargetObject).
			AddFiles("src/core.cpp").
			AddIncludes("include").
			AddCxxFlags("-Wall", "-Wextra", "-"+ctx.String("optimization"))
		if ctx.Bool("debug") {
			coreObj.AddCxxFlags("-g", "-DDEBUG")
		}

		ctx.Target("utils_obj").
			SetKind(api.TargetObject).
			AddFiles("src/utils.cpp").
			AddIncludes("include")

		var mylib *api.Target
		if ctx.Bool("shared_lib") {
			mylib = ctx.Target("mylib").
				SetKind(api.TargetShared).
				AddFiles("src/library.cpp").
				AddIncludes("src/internal").
				AddPublicIncludes("include").
				AddDeps("core_obj", "utils_obj").
				AddDefines("THREAD_COUNT="+strconv.Itoa(threads), "PREFIX=\""+prefix+"\"").
				AddCxxFlags("-fPIC").
				AddLdFlags(sonameFlag)
		} else {
			mylib = ctx.Target("mylib").
				SetKind(api.TargetStatic).
				AddFiles("src/library.cpp").
				AddIncludes("src/internal").
				AddPublicIncludes("include").
				AddDeps("core_obj", "utils_obj").
				AddDefines("THREAD_COUNT="+strconv.Itoa(threads), "PREFIX=\""+prefix+"\"")
		}
		if ctx.Bool("ssl") {
			mylib.AddDefines("USE_SSL", "SSL_VERSION=\""+sslVersion+"\"")
		}

		myapp := ctx.Target("myapp").
			SetKind(api.TargetBinary).
			AddFiles("src/main.cpp").
			AddDeps("mylib").
			AddDefines("PREFIX=\"" + prefix + "\"").
			AddLdFlags(asNeededFlag)
		if ctx.Bool("ssl") {
			myapp.AddDefines("USE_SSL", "SSL_VERSION=\""+sslVersion+"\"").AddLinks("ssl", "crypto")
		}
		if ctx.Bool("debug") {
			myapp.AddCxxFlags("-g", "-fsanitize=address").AddLdFlags("-fsanitize=address")
		}
		if ctx.Bool("verbose") {
			myapp.AddCxxFlags("-v")
		}

		ctx.Target("benchmark").
			SetKind(api.TargetBinary).
			AddFiles("src/benchmark.cpp").
			AddDeps("core_obj").
			AddCxxFlags("-O3", "-DNDEBUG").
			SetDefault(false)

		if ctx.Bool("verbose") {
			ctx.Target("debug_info").
				SetKind(api.TargetBinary).
				AddFiles("src/debug.cpp").
				AddDefines("VERBOSE_MODE").
				SetDefault(false)
		}
	})
}
