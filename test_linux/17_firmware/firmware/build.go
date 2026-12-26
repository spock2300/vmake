package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

const (
	partUboot      = 0x0000000
	partUbootSize  = 1 * 1024 * 1024
	partConfig     = partUboot + partUbootSize
	partConfigSize = 1 * 1024 * 1024
	partKernel     = partConfig + partConfigSize
	partKernelSize = 8 * 1024 * 1024
	partMainRootfs = partKernel + partKernelSize
	partMainSize   = 32 * 1024 * 1024
	partRecovery   = partMainRootfs + partMainSize
	partRecSize    = 16 * 1024 * 1024
	partApp        = partRecovery + partRecSize
	partAppSize    = 16 * 1024 * 1024
	totalImage     = partApp + partAppSize
)

type partition struct {
	name   string
	source string
	offset int64
	size   int64
}

func Main(p *api.Package) {
	p.AddRequires("//uboot", "//linux", "//images/main_rootfs", "//images/recovery_rootfs", "//images/app_partition", "//configs")

	p.OnBuild(func(ctx *api.BuildContext) {
		fw := ctx.Target("firmware").SetKind(api.TargetVoid).
			AddOutputs("firmware.img").
			UseRequires()
		ubootBin := fw.UseTargetOutput("//uboot:uboot")
		configsStage := fw.UseTargetOutput("//configs:configs")
		kernelImg := fw.UseTargetOutput("//linux:linux")
		mainRootfs := fw.UseTargetOutput("//images/main_rootfs:main_rootfs")
		recoveryRootfs := fw.UseTargetOutput("//images/recovery_rootfs:recovery_rootfs")
		appPart := fw.UseTargetOutput("//images/app_partition:app_partition")

		fw.SetBuildFunc(func(act *api.ActionContext) error {
			layout := []partition{
				{"uboot", ubootBin, partUboot, partUbootSize},
				{"config", configsStage, partConfig, partConfigSize},
				{"kernel", kernelImg, partKernel, partKernelSize},
				{"main_rootfs", mainRootfs, partMainRootfs, partMainSize},
				{"recovery_rootfs", recoveryRootfs, partRecovery, partRecSize},
				{"app_partition", appPart, partApp, partAppSize},
			}
			return packImage(layout, act.BuildPath("firmware.img"))
		})
	})
}

func packImage(layout []partition, output string) error {
	for _, p := range layout {
		if _, err := os.Stat(p.source); err != nil {
			return fmt.Errorf("missing partition source %s: %w", p.name, err)
		}
	}

	f, err := os.Create(output)
	if err != nil {
		return err
	}
	defer f.Close()

	if err := f.Truncate(totalImage); err != nil {
		return err
	}

	padding := make([]byte, 4096)
	for i := range padding {
		padding[i] = 0xFF
	}

	for _, p := range layout {
		info, err := os.Stat(p.source)
		if err != nil {
			return err
		}
		size := info.Size()

		if info.IsDir() {
			if err := writeDirFlat(f, p.source, p.offset, p.size, padding); err != nil {
				return err
			}
		} else {
			if err := writeFileAt(f, p.source, p.offset); err != nil {
				return err
			}
			if size < p.size {
				padSize := p.size - size
				if err := padWith(f, p.offset+size, padSize, padding); err != nil {
					return err
				}
			}
		}
		fmt.Printf("  [%-15s] offset=0x%07x size=%d (%d MB reserved)\n",
			p.name, p.offset, size, p.size/(1024*1024))
	}

	fmt.Printf("  firmware.img: total=%d bytes (%.1f MB)\n", totalImage, float64(totalImage)/(1024*1024))
	return nil
}

func writeFileAt(f *os.File, src string, offset int64) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(data, offset)
	return err
}

func writeDirFlat(f *os.File, srcDir string, offset, size int64, padding []byte) error {
	written := int64(0)
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(srcDir, e.Name()))
		if err != nil {
			return err
		}
		if _, err := f.WriteAt(data, offset+written); err != nil {
			return err
		}
		written += int64(len(data))
		if written >= size {
			break
		}
	}
	if written < size {
		return padWith(f, offset+written, size-written, padding)
	}
	return nil
}

func padWith(f *os.File, offset, size int64, padding []byte) error {
	for size > 0 {
		chunk := int64(len(padding))
		if chunk > size {
			chunk = size
		}
		if _, err := f.WriteAt(padding[:chunk], offset); err != nil {
			return err
		}
		offset += chunk
		size -= chunk
	}
	return nil
}
