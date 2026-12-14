package api

import "sync"

type activeExecDirEntry struct {
	dirs []string
}

var (
	activeExecDirMu    sync.RWMutex
	activeExecDirByPkg = make(map[string]*activeExecDirEntry)
)

func BindActiveExecDir(pkgName string) string {
	activeExecDirMu.RLock()
	defer activeExecDirMu.RUnlock()
	entry := activeExecDirByPkg[pkgName]
	if entry == nil || len(entry.dirs) == 0 {
		return ""
	}
	return entry.dirs[len(entry.dirs)-1]
}

func execInDir(pkgName, dir string, fn func()) {
	if dir == "" {
		fn()
		return
	}
	activeExecDirMu.Lock()
	entry := activeExecDirByPkg[pkgName]
	if entry == nil {
		entry = &activeExecDirEntry{}
		activeExecDirByPkg[pkgName] = entry
	}
	entry.dirs = append(entry.dirs, dir)
	activeExecDirMu.Unlock()
	defer func() {
		activeExecDirMu.Lock()
		entry := activeExecDirByPkg[pkgName]
		if entry != nil && len(entry.dirs) > 0 {
			entry.dirs = entry.dirs[:len(entry.dirs)-1]
			if len(entry.dirs) == 0 {
				delete(activeExecDirByPkg, pkgName)
			}
		}
		activeExecDirMu.Unlock()
	}()
	fn()
}
