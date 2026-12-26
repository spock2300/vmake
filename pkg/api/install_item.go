package api

import (
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/scriptwatch"
)

type InstallItem struct {
	Src  string
	Dest string
}

type InstallFilterFunc = func(path string, isTargetOutput bool) bool

type installItemHolder struct {
	ownerPkg string
	ownerCtx *BuildContext
	items    []InstallItem
	filter   func(path string, isTargetOutput bool) bool
}

func (h *installItemHolder) addInstalls(src, dest string) {
	if h.ownerCtx != nil {
		h.ownerCtx.requireMutable("AddInstalls")
	}
	if err := fs.ValidateInstallDestination(dest); err != nil {
		fatalScript(h.ownerPkg, "AddInstalls", "%w", err)
	}
	h.items = append(h.items, InstallItem{Src: src, Dest: dest})
}

func (h *installItemHolder) setInstallFilter(filter func(path string, isTargetOutput bool) bool) {
	if h.ownerCtx != nil {
		h.ownerCtx.requireMutable("SetInstallFilter")
	}
	h.filter = filter
	if filter != nil {
		h.filter = func(path string, isTargetOutput bool) bool {
			defer scriptwatch.Enter()()
			return filter(path, isTargetOutput)
		}
	}
}
