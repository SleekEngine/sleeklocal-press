package runtimes

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ExtractStats captures honest disk savings from trimming runtime archives on extraction.
type ExtractStats struct {
	RawZipBytes       int64   `json:"raw_zip_bytes"`
	UntrimmedBytes    int64   `json:"untrimmed_bytes"`
	ExtractedBytes    int64   `json:"extracted_bytes"`
	SavedBytes        int64   `json:"saved_bytes"`
	SavedPercent      float64 `json:"saved_percent"`
	FilesExtracted    int     `json:"files_extracted"`
	FilesSkipped      int     `json:"files_skipped"`
}

// WordPress + WP-CLI + Adminer required Windows PHP extensions.
var keptPHPExtensions = map[string]struct{}{
	"php_curl.dll":       {},
	"php_exif.dll":       {},
	"php_fileinfo.dll":   {},
	"php_ftp.dll":        {},
	"php_gd.dll":         {},
	"php_gettext.dll":    {},
	"php_intl.dll":       {},
	"php_mbstring.dll":   {},
	"php_mysqli.dll":     {},
	"php_opcache.dll":    {},
	"php_openssl.dll":    {},
	"php_pdo_mysql.dll":  {},
	"php_pdo_sqlite.dll": {},
	"php_soap.dll":       {},
	"php_sockets.dll":    {},
	"php_sodium.dll":     {},
	"php_sqlite3.dll":    {},
	"php_xsl.dll":        {},
	"php_zip.dll":        {},
}

// Core MariaDB binaries kept for SleekLocal.
var keptMariaDBBinaries = map[string]struct{}{
	"mariadbd.exe":           {},
	"mariadb.exe":            {},
	"mariadb-dump.exe":       {},
	"mariadb-check.exe":      {},
	"mariadb-install-db.exe": {},
	"mariadb-admin.exe":      {},
	"my_print_defaults.exe":  {},
	// Keep compatibility shims if present in 11.4 packages
	"mysqld.exe":          {},
	"mysql.exe":           {},
	"mysqldump.exe":       {},
	"mysqlcheck.exe":      {},
	"mysqladmin.exe":      {},
	"mysql_install_db.exe": {},
}

// ShouldExtractEntry returns (keep, relativeOutputPath) for a zip member under a given trim profile.
func ShouldExtractEntry(profile, zipName string) (bool, string) {
	norm := strings.TrimPrefix(path.Clean(strings.ReplaceAll(zipName, "\\", "/")), "/")
	if norm == "." || norm == "" || strings.HasPrefix(norm, "..") || strings.Contains(norm, "/../") {
		return false, ""
	}
	lower := strings.ToLower(norm)

	switch profile {
	case "caddy":
		base := strings.ToLower(path.Base(norm))
		if base == "caddy.exe" || base == "license" {
			return true, path.Base(norm)
		}
		return false, ""

	case "php":
		// Skip dev SDK, extras, debug symbols, and non-essential CLI tools.
		if strings.HasPrefix(lower, "dev/") || lower == "dev" ||
			strings.HasPrefix(lower, "extras/") || lower == "extras" ||
			strings.HasSuffix(lower, ".pdb") {
			return false, ""
		}
		base := strings.ToLower(path.Base(norm))
		if base == "phpdbg.exe" || base == "php-win.exe" || base == "deplister.exe" {
			return false, ""
		}
		// Trim ext/ to WordPress/WP-CLI essentials only.
		if strings.HasPrefix(lower, "ext/") {
			extFile := strings.TrimPrefix(lower, "ext/")
			if _, ok := keptPHPExtensions[extFile]; !ok {
				return false, ""
			}
			return true, norm
		}
		return true, norm

	case "mariadb":
		// Strip top-level directory (e.g. "mariadb-11.4.14-winx64/...").
		parts := strings.SplitN(norm, "/", 2)
		if len(parts) < 2 || parts[1] == "" {
			return false, ""
		}
		rel := parts[1]
		relLower := strings.ToLower(rel)

		if strings.HasSuffix(relLower, ".pdb") {
			return false, ""
		}
		// Keep required binaries and runtime DLLs in bin/.
		if strings.HasPrefix(relLower, "bin/") {
			base := strings.ToLower(path.Base(rel))
			if strings.HasSuffix(base, ".dll") {
				return true, rel
			}
			if _, ok := keptMariaDBBinaries[base]; ok {
				return true, rel
			}
			return false, ""
		}
		// Keep share/ charsets, English error messages, and SQL bootstrap scripts required by mariadb-install-db.
		if strings.HasPrefix(relLower, "share/") {
			sub := strings.TrimPrefix(relLower, "share/")
			if strings.HasPrefix(sub, "charsets/") ||
				strings.HasPrefix(sub, "english/") ||
				!strings.Contains(sub, "/") {
				return true, rel
			}
			return false, ""
		}
		// Keep license/readme at root for compliance.
		if !strings.Contains(relLower, "/") && (strings.HasPrefix(relLower, "copying") || strings.HasPrefix(relLower, "license")) {
			return true, rel
		}
		return false, ""

	case "imagick":
		// Skip huge debug symbols, examples, tests, and changelogs (cuts disk usage by >60%).
		if strings.HasSuffix(lower, ".pdb") ||
			strings.HasPrefix(lower, "examples/") || lower == "examples" ||
			strings.HasPrefix(lower, "tests/") || lower == "tests" {
			return false, ""
		}
		// Keep ImageMagick XML configuration files under config/.
		if strings.HasPrefix(lower, "config/") && strings.HasSuffix(lower, ".xml") {
			return true, norm
		}
		// Keep top-level php_imagick.dll, CORE_RL_*.dll, IM_MOD_RL_*.dll, FILTER_*.dll, and LICENSE files.
		if !strings.Contains(lower, "/") {
			if strings.HasSuffix(lower, ".dll") || strings.HasPrefix(lower, "license") {
				return true, norm
			}
		}
		return false, ""

	case "strip_top":
		parts := strings.SplitN(norm, "/", 2)
		if len(parts) < 2 || parts[1] == "" {
			return false, ""
		}
		return true, parts[1]

	default:
		return true, norm
	}
}

// ExtractZipTrimmed extracts zipPath into destDir applying trimProfile with Zip-Slip protection.
func ExtractZipTrimmed(zipPath, destDir, trimProfile string) (ExtractStats, error) {
	return ExtractZipTrimmedWithProgress(zipPath, destDir, trimProfile, nil)
}

// ExtractZipTrimmedWithProgress extracts zipPath into destDir applying trimProfile with Zip-Slip
// protection and invokes onProgress(extractedFiles, totalFilesToExtract) periodically (~every 150 files
// and on completion) when onProgress is non-nil.
func ExtractZipTrimmedWithProgress(zipPath, destDir, trimProfile string, onProgress func(extracted, total int)) (ExtractStats, error) {
	fi, err := os.Stat(zipPath)
	if err != nil {
		return ExtractStats{}, err
	}
	stats := ExtractStats{RawZipBytes: fi.Size()}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return stats, fmt.Errorf("open zip %s: %w", zipPath, err)
	}
	defer zr.Close()

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return stats, err
	}
	if err := os.MkdirAll(absDest, 0o700); err != nil {
		return stats, err
	}

	totalToExtract := 0
	if onProgress != nil {
		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			if keep, _ := ShouldExtractEntry(trimProfile, f.Name); keep {
				totalToExtract++
			}
		}
	}

	destPrefix := absDest + string(os.PathSeparator)
	destPrefixLower := strings.ToLower(destPrefix)
	createdDirs := map[string]struct{}{
		strings.ToLower(absDest): {},
	}
	copyBuf := make([]byte, 64*1024)

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		stats.UntrimmedBytes += int64(f.UncompressedSize64)

		keep, relOut := ShouldExtractEntry(trimProfile, f.Name)
		if !keep {
			stats.FilesSkipped++
			continue
		}

		targetPath := filepath.Join(absDest, filepath.FromSlash(relOut))
		absTarget, err := filepath.Abs(targetPath)
		if err != nil {
			return stats, err
		}
		if !strings.HasPrefix(strings.ToLower(absTarget), destPrefixLower) {
			return stats, fmt.Errorf("blocked zip-slip path %q", f.Name)
		}

		parentDir := filepath.Dir(absTarget)
		parentKey := strings.ToLower(parentDir)
		if _, ok := createdDirs[parentKey]; !ok {
			if err := os.MkdirAll(parentDir, 0o700); err != nil {
				return stats, err
			}
			createdDirs[parentKey] = struct{}{}
		}

		if err := extractSingleZipFile(f, absTarget, copyBuf); err != nil {
			return stats, err
		}
		stats.ExtractedBytes += int64(f.UncompressedSize64)
		stats.FilesExtracted++

		if onProgress != nil && totalToExtract > 0 && (stats.FilesExtracted%150 == 0 || stats.FilesExtracted == totalToExtract) {
			onProgress(stats.FilesExtracted, totalToExtract)
		}
	}

	stats.SavedBytes = stats.UntrimmedBytes - stats.ExtractedBytes
	if stats.UntrimmedBytes > 0 {
		stats.SavedPercent = (float64(stats.SavedBytes) / float64(stats.UntrimmedBytes)) * 100.0
	}
	return stats, nil
}

func extractSingleZipFile(f *zip.File, targetPath string, copyBuf []byte) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("open zip entry %s: %w", f.Name, err)
	}
	defer rc.Close()

	out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create extracted file %s: %w", targetPath, err)
	}
	if _, err := io.CopyBuffer(out, rc, copyBuf); err != nil {
		_ = out.Close()
		return fmt.Errorf("extract %s: %w", f.Name, err)
	}
	return out.Close()
}
