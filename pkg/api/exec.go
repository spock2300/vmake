package api

import (
	"os"
	"sync"
)

var (
	activeExecDirMu sync.RWMutex
	activeExecDir   string
)

func BindActiveExecDir() string {
	activeExecDirMu.RLock()
	defer activeExecDirMu.RUnlock()
	return activeExecDir
}

func execInDir(dir string, fn func()) {
	if dir == "" {
		fn()
		return
	}
	origDir, err := os.Getwd()
	if err != nil {
		fatalScript("", "working directory", "%v", err)
	}
	if err := os.Chdir(dir); err != nil {
		fatalScript("", "working directory", "%v", err)
	}
	activeExecDirMu.Lock()
	prevExecDir := activeExecDir
	activeExecDir = dir
	activeExecDirMu.Unlock()
	defer func() {
		activeExecDirMu.Lock()
		activeExecDir = prevExecDir
		activeExecDirMu.Unlock()
		if err := os.Chdir(origDir); err != nil {
			fatalScript("", "restore working directory", "%v", err)
		}
	}()
	fn()
}
