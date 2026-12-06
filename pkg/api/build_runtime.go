package api

import "os"

func parallelEnvironment() map[string]string {
	env := make(map[string]string)
	for _, key := range []string{"MAKEFLAGS", "MFLAGS", "GNUMAKEFLAGS", "CMAKE_BUILD_PARALLEL_LEVEL", "CMAKE_INSTALL_PARALLEL_LEVEL"} {
		if value, exists := os.LookupEnv(key); exists {
			env[key] = value
		}
	}
	return env
}
