//go:build windows

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// VCRuntimeDownloadURL is the official Microsoft Visual C++ 2015-2022 Redistributable (x64) link.
const VCRuntimeDownloadURL = "https://aka.ms/vs/17/release/vc_redist.x64.exe"

// VCRuntimeStatus reports whether the Visual C++ 2015-2022 x64 runtime DLLs required by
// official windows.php.net PHP builds are present in Windows\System32.
type VCRuntimeStatus struct {
	Present     bool     `json:"present"`
	SystemDir   string   `json:"system_dir"`
	MissingDLLs []string `json:"missing_dlls,omitempty"`
	DownloadURL string   `json:"download_url"`
	Warning     string   `json:"warning,omitempty"`
}

// CheckVCRuntime verifies System32\vcruntime140.dll and vcruntime140_1.dll.
func CheckVCRuntime() VCRuntimeStatus {
	sysRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = strings.TrimSpace(os.Getenv("WINDIR"))
	}
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	return checkVCRuntimeInDir(filepath.Join(sysRoot, "System32"))
}

func checkVCRuntimeInDir(sysDir string) VCRuntimeStatus {
	required := []string{"vcruntime140.dll", "vcruntime140_1.dll"}
	var missing []string
	for _, dll := range required {
		p := filepath.Join(sysDir, dll)
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() {
			missing = append(missing, dll)
		}
	}
	st := VCRuntimeStatus{
		Present:     len(missing) == 0,
		SystemDir:   sysDir,
		MissingDLLs: missing,
		DownloadURL: VCRuntimeDownloadURL,
	}
	if !st.Present {
		st.Warning = fmt.Sprintf(
			"Microsoft Visual C++ 2015-2022 x64 Runtime appears to be missing (%s not found in %s). PHP may fail to start with exit code 0xC0000135 until installed: %s",
			strings.Join(missing, ", "),
			sysDir,
			VCRuntimeDownloadURL,
		)
	}
	return st
}
