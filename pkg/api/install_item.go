package api

import (
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/scriptwatch"
)

type InstallItem struct {
	Src  string
	Dest string
}

type InstallFilterFunc func(path string, isTargetOutput bool) bool

type InstallItemHolder struct {
	ownerPkg string
	items    []InstallItem
	filter   InstallFilterFunc
}

func (h *InstallItemHolder) AddInstalls(src, dest string) *InstallItemHolder {
	if err := fs.ValidateInstallDestination(dest); err != nil {
		fatalScript(h.ownerPkg, "AddInstalls", "%w", err)
	}
	h.items = append(h.items, InstallItem{Src: src, Dest: dest})
	return h
}

func (h *InstallItemHolder) GetInstallItems() []InstallItem {
	return h.items
}

func (h *InstallItemHolder) SetInstallFilter(filter InstallFilterFunc) *InstallItemHolder {
	h.filter = filter
	if filter != nil {
		h.filter = func(path string, isTargetOutput bool) bool {
			defer scriptwatch.Enter()()
			return filter(path, isTargetOutput)
		}
	}
	return h
}

func (h *InstallItemHolder) GetInstallFilter() InstallFilterFunc {
	return h.filter
}
