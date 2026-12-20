package yaegibase

import (
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/traefik/yaegi/interp"

	"github.com/spock2300/vmake/internal/scriptfs"
)

func TestInspectionExposesReadOnlyDebugELF(t *testing.T) {
	i, err := NewReadOnly(interp.Options{}, nil, scriptfs.New(t.TempDir()).Exports())
	if err != nil {
		t.Fatal(err)
	}
	syms := i.Symbols("debug/elf")["debug/elf"]
	for name, want := range map[string]reflect.Type{
		"File":          reflect.TypeFor[*elf.File](),
		"Section":       reflect.TypeFor[*elf.Section](),
		"SectionHeader": reflect.TypeFor[*elf.SectionHeader](),
	} {
		got, ok := syms[name]
		if !ok {
			t.Fatalf("debug/elf.%s missing from read-only inspection", name)
		}
		if got.Type() != want {
			t.Fatalf("debug/elf.%s type = %v, want %v", name, got.Type(), want)
		}
	}
	for name, real := range map[string]any{
		"Open":    elf.Open,
		"NewFile": elf.NewFile,
	} {
		got, ok := syms[name]
		if !ok || got.Kind() != reflect.Func {
			t.Fatalf("debug/elf.%s missing or not func", name)
		}
		if got.Pointer() != reflect.ValueOf(real).Pointer() {
			t.Fatalf("debug/elf.%s was wrapped", name)
		}
	}
}

func TestInspectionEvaluatesDebugELFBuildScriptCode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "minimal.elf")
	if err := os.WriteFile(path, minimalELF32WithRelSection(), 0o644); err != nil {
		t.Fatal(err)
	}
	i, err := NewReadOnly(interp.Options{}, nil, scriptfs.New(t.TempDir()).Exports())
	if err != nil {
		t.Fatal(err)
	}
	const source = `package main

import (
	"debug/elf"
	"io"
)

func SectionType(sec *elf.Section) elf.SectionType {
	return sec.Type
}

func SectionHeaderType(hdr elf.SectionHeader) elf.SectionType {
	return hdr.Type
}

func ParseReader(r io.ReaderAt) (*elf.File, error) {
	return elf.NewFile(r)
}

func InspectELF(path string) int {
	f, err := elf.Open(path)
	if err != nil {
		return -1
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS32 && f.Class != elf.ELFCLASS64 {
		return -2
	}
	total := 0
	for _, sec := range f.Sections {
		if SectionType(sec) != elf.SHT_REL && sec.Type != elf.SHT_RELA {
			continue
		}
		if sec.Link != 1 || SectionHeaderType(sec.SectionHeader) != sec.Type {
			return -3
		}
		data, err := sec.Data()
		if err != nil {
			return -4
		}
		total += len(data)
	}
	return total
}
`
	if err := EvalSource(i, source); err != nil {
		t.Fatalf("read-only interpreter rejected debug/elf build script code: %v", err)
	}
	got, err := i.Eval("InspectELF(" + strconv.Quote(path) + ")")
	if err != nil {
		t.Fatalf("InspectELF evaluation failed: %v", err)
	}
	if got.Int() != 0 {
		t.Fatalf("InspectELF = %d, want 0", got.Int())
	}
}

func minimalELF32WithRelSection() []byte {
	const ehdrSize = 52
	const shdrSize = 40
	data := make([]byte, ehdrSize+2*shdrSize)
	copy(data[:16], []byte{0x7f, 'E', 'L', 'F', 1, 1, 1})
	binary.LittleEndian.PutUint16(data[16:], 1)
	binary.LittleEndian.PutUint16(data[18:], 3)
	binary.LittleEndian.PutUint32(data[20:], 1)
	binary.LittleEndian.PutUint32(data[32:], ehdrSize)
	binary.LittleEndian.PutUint16(data[40:], ehdrSize)
	binary.LittleEndian.PutUint16(data[46:], shdrSize)
	binary.LittleEndian.PutUint16(data[48:], 2)
	sh := data[ehdrSize+shdrSize:]
	binary.LittleEndian.PutUint32(sh[4:], uint32(elf.SHT_REL))
	binary.LittleEndian.PutUint32(sh[24:], 1)
	return data
}
