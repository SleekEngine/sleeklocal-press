package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildSysoValidCOFFAndResources(t *testing.T) {
	icoPath := filepath.Join("..", "..", "internal", "tray", "assets", "sleeklocal.ico")
	icoBytes, err := os.ReadFile(icoPath)
	if err != nil {
		t.Fatalf("read sleeklocal.ico: %v", err)
	}

	vi := versionInfo{
		Major:            0,
		Minor:            1,
		Patch:            0,
		Build:            0,
		ProductVersion:   "0.1.0",
		FileVersion:      "0.1.0.0",
		ProductName:      "SleekLocal",
		CompanyName:      "SleekEngine",
		FileDescription:  "SleekLocal Press Desktop",
		InternalName:     "slpress-desktop.exe",
		OriginalFilename: "slpress-desktop.exe",
		LegalCopyright:   "Copyright (c) SleekEngine",
	}
	manifest := buildManifestXML("slpress-desktop.exe", "SleekLocal Press Desktop", "0.1.0.0", true)
	syso, err := buildSyso(icoBytes, vi, manifest)
	if err != nil {
		t.Fatalf("buildSyso: %v", err)
	}

	// Verify COFF AMD64 header + .rsrc section header.
	if len(syso) < 60 {
		t.Fatalf("syso too short: %d", len(syso))
	}
	if got := binary.LittleEndian.Uint16(syso[0:2]); got != imageFileMachineAMD64 {
		t.Fatalf("expected AMD64 machine 0x%x, got 0x%x", imageFileMachineAMD64, got)
	}
	if got := binary.LittleEndian.Uint16(syso[2:4]); got != 1 {
		t.Fatalf("expected 1 section, got %d", got)
	}
	secName := strings.TrimRight(string(syso[20:28]), "\x00")
	if secName != ".rsrc" {
		t.Fatalf("expected .rsrc section, got %q", secName)
	}
	nRelocs := binary.LittleEndian.Uint16(syso[52:54])
	// 6 icon images + 1 group icon + 1 version info + 1 manifest = 9 leaves
	if nRelocs != 9 {
		t.Fatalf("expected 9 resource relocations (6 icons + group + version + manifest), got %d", nRelocs)
	}

	// Verify key UTF-16LE metadata strings and PerMonitorV2 manifest are embedded.
	for _, needle := range []string{"SleekLocal", "SleekEngine", "SleekLocal Press Desktop", "0.1.0"} {
		if !bytes.Contains(syso, encodeUTF16Z(needle)) {
			t.Fatalf("expected UTF-16LE string %q in .syso", needle)
		}
	}
	if !bytes.Contains(syso, []byte("PerMonitorV2")) || !bytes.Contains(syso, []byte(`level="asInvoker"`)) {
		t.Fatalf("expected PerMonitorV2 and asInvoker manifest in .syso")
	}
}

func TestParseSemVer(t *testing.T) {
	maj, min, pat, bld, clean, err := parseSemVer("v0.1.0")
	if err != nil {
		t.Fatalf("parseSemVer: %v", err)
	}
	if maj != 0 || min != 1 || pat != 0 || bld != 0 || clean != "0.1.0" {
		t.Fatalf("unexpected parsed version: %d.%d.%d.%d (%q)", maj, min, pat, bld, clean)
	}
}
