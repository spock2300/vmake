package snapshot

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type canonicalWriter struct {
	buf bytes.Buffer
}

func (w *canonicalWriter) u64(value uint64) {
	var raw [8]byte
	binary.BigEndian.PutUint64(raw[:], value)
	w.buf.Write(raw[:])
}

func (w *canonicalWriter) str(value string) {
	w.u64(uint64(len(value)))
	w.buf.WriteString(value)
}

func (w *canonicalWriter) list(label string, values []string) {
	sort.Strings(values)
	unique := values[:0]
	for _, value := range values {
		if len(unique) == 0 || unique[len(unique)-1] != value {
			unique = append(unique, value)
		}
	}
	w.str(label)
	w.u64(uint64(len(unique)))
	for _, value := range unique {
		w.str(value)
	}
}

func skipELFSection(name string) bool {
	switch name {
	case "", ".comment", ".symtab", ".strtab", ".shstrtab", ".gnu.hash", ".hash", ".gnu_debuglink", ".gnu_debugaltlink", ".gdb_index", ".llvm_addrsig":
		return true
	}
	for _, prefix := range []string{".debug", ".zdebug", ".note", ".gnu.build", ".rela", ".rel.", ".relr", ".plt", ".got", ".llvm"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func canonicalProgramHeader(program *elf.Prog) (string, bool) {
	switch program.Type {
	case elf.PT_LOAD, elf.PT_DYNAMIC, elf.PT_INTERP, elf.PT_PHDR, elf.PT_TLS, elf.PT_GNU_RELRO, elf.PT_GNU_STACK:
		return fmt.Sprintf("type=%d flags=%d", program.Type, program.Flags), true
	default:
		return "", false
	}
}

func elfSymbolSection(ef *elf.File, symbol elf.Symbol) string {
	switch symbol.Section {
	case elf.SHN_UNDEF:
		return "UNDEF"
	case elf.SHN_ABS:
		return "ABS"
	case elf.SHN_COMMON:
		return "COMMON"
	}
	index := int(symbol.Section)
	if index >= 0 && index < len(ef.Sections) {
		return ef.Sections[index].Name
	}
	return fmt.Sprintf("section-%d", index)
}

// canonicalELFPayload reduces an ELF artifact to the stable, meaningful build
// facts that do not depend on the checkout path, DWARF layout, linker build-id,
// compiler comment or local machine code layout: architecture/type, program
// header kinds, non-debug section descriptors, dynamic dependencies and
// non-local symbols. Source content is tracked separately by the source tree
// hash in the snapshot.
func canonicalELFPayload(data []byte, normalize func([]byte) []byte) ([]byte, error) {
	ef, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("parse ELF artifact: %w", err)
	}
	defer ef.Close()

	w := &canonicalWriter{}
	w.str("vmake-snapshot-elf-v1")
	w.u64(uint64(ef.Class))
	w.u64(uint64(ef.Data))
	w.u64(uint64(ef.Type))
	w.u64(uint64(ef.Machine))
	w.u64(uint64(ef.OSABI))
	w.u64(uint64(ef.ABIVersion))

	var programHeaders []string
	for _, program := range ef.Progs {
		if header, ok := canonicalProgramHeader(program); ok {
			programHeaders = append(programHeaders, header)
		}
	}
	w.list("program-headers", programHeaders)

	var sections []string
	for _, section := range ef.Sections {
		if skipELFSection(section.Name) {
			continue
		}
		sections = append(sections, fmt.Sprintf("%s|type=%d|flags=%d", section.Name, section.Type, section.Flags))
	}
	w.list("sections", sections)

	needed, _ := ef.DynString(elf.DT_NEEDED)
	w.list("needed", normalizeStrings(needed, normalize))
	soname, _ := ef.DynString(elf.DT_SONAME)
	w.list("soname", normalizeStrings(soname, normalize))

	var symbols []string
	addSymbols := func(symbolsList []elf.Symbol) {
		for _, symbol := range symbolsList {
			typ := elf.SymType(symbol.Info & 0xf)
			bind := elf.SymBind(symbol.Info >> 4)
			if symbol.Name == "" || typ == elf.STT_FILE || typ == elf.STT_SECTION || bind == elf.STB_LOCAL {
				continue
			}
			symbols = append(symbols, fmt.Sprintf("%s|type=%d|bind=%d|vis=%d|section=%s",
				symbol.Name, typ, bind, elf.SymVis(symbol.Other&0x3), elfSymbolSection(ef, symbol)))
		}
	}
	if symbolsList, err := ef.Symbols(); err == nil {
		addSymbols(symbolsList)
	} else if !errors.Is(err, elf.ErrNoSymbols) {
		return nil, fmt.Errorf("read ELF symbols: %w", err)
	}
	if symbolsList, err := ef.DynamicSymbols(); err == nil {
		addSymbols(symbolsList)
	} else if !errors.Is(err, elf.ErrNoSymbols) {
		return nil, fmt.Errorf("read ELF dynamic symbols: %w", err)
	}
	w.list("symbols", symbols)
	return w.buf.Bytes(), nil
}

func normalizeStrings(values []string, normalize func([]byte) []byte) []string {
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		normalized = append(normalized, string(normalize([]byte(value))))
	}
	return normalized
}

// artifactDigest hashes text/fallback artifacts after path normalization, and
// ELF artifacts through their canonical semantic payload so baselines are
// independent of checkout path length and compiler/build metadata while still
// checking architecture, linkage, sections and exported/undefined symbols.
func artifactDigest(data []byte, normalize func([]byte) []byte) (string, int64, error) {
	if bytes.HasPrefix(data, []byte{0x7f, 'E', 'L', 'F'}) {
		payload, err := canonicalELFPayload(data, normalize)
		if err != nil {
			return "", 0, err
		}
		sum := sha256.Sum256(payload)
		return hex.EncodeToString(sum[:]), int64(len(payload)), nil
	}
	normalized := normalize(data)
	sum := sha256.Sum256(normalized)
	return hex.EncodeToString(sum[:]), int64(len(normalized)), nil
}
