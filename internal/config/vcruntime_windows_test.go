//go:build windows

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckVCRuntimeInDirH7(t *testing.T) {
	emptyDir := t.TempDir()
	stMissing := checkVCRuntimeInDir(emptyDir)
	if stMissing.Present {
		t.Fatalf("expected Present=false for empty dir")
	}
	if len(stMissing.MissingDLLs) != 2 {
		t.Fatalf("expected 2 missing DLLs, got %v", stMissing.MissingDLLs)
	}
	if !strings.Contains(stMissing.Warning, VCRuntimeDownloadURL) {
		t.Fatalf("expected warning to contain download link, got: %s", stMissing.Warning)
	}

	// Seed only one DLL -> still missing vcruntime140_1.dll.
	_ = os.WriteFile(filepath.Join(emptyDir, "vcruntime140.dll"), []byte("dll"), 0o600)
	stPartial := checkVCRuntimeInDir(emptyDir)
	if stPartial.Present || len(stPartial.MissingDLLs) != 1 || stPartial.MissingDLLs[0] != "vcruntime140_1.dll" {
		t.Fatalf("unexpected partial status: %+v", stPartial)
	}

	// Seed second DLL -> Present=true, no warning.
	_ = os.WriteFile(filepath.Join(emptyDir, "vcruntime140_1.dll"), []byte("dll"), 0o600)
	stOK := checkVCRuntimeInDir(emptyDir)
	if !stOK.Present || len(stOK.MissingDLLs) != 0 || stOK.Warning != "" {
		t.Fatalf("expected Present=true with no warnings, got %+v", stOK)
	}
}
