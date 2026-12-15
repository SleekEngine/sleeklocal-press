//go:build windows

package snapshot

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/sites"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

const (
	// MaxAutoSnapshotsPerSite is the bounded retention cap enforced automatically and by `slpress gc`.
	MaxAutoSnapshotsPerSite = 5
)

// Metadata is stored at <site>\snapshots\<id>\snapshot.json.
type Metadata struct {
	ID            string `json:"id"`
	Slug          string `json:"slug"`
	Label         string `json:"label"`
	Kind          string `json:"kind"` // "manual" or "auto"
	DBMode        string `json:"db_mode"`
	DBVersion     string `json:"db_version"`
	IncludesFiles bool   `json:"includes_files"`
	SizeBytes     int64  `json:"size_bytes"`
	CreatedAt     string `json:"created_at"`
}

// Save captures a database snapshot (and optional wp-content.zip minus uploads/cache/junctions)
// inside <site>\snapshots\<id>. For kind=="auto", automatically prunes to keep the newest 5 auto-snapshots.
func Save(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	sp config.SitePaths,
	mariadbPort int,
	label string,
	kind string,
	includeFiles bool,
) (Metadata, error) {
	if kind != "auto" {
		kind = "manual"
	}
	cleanLabel := sanitizeLabel(label)
	if cleanLabel == "" {
		if kind == "auto" {
			cleanLabel = "auto"
		} else {
			cleanLabel = "snapshot"
		}
	}

	now := time.Now().UTC()
	id := fmt.Sprintf("%s-%s", now.Format("20060102-150405"), cleanLabel)
	snapDir := filepath.Join(sp.SnapshotsDir, id)
	// Avoid same-second collisions cleanly.
	for i := 1; i < 100; i++ {
		if _, err := os.Stat(snapDir); os.IsNotExist(err) {
			break
		}
		id = fmt.Sprintf("%s-%s-%d", now.Format("20060102-150405"), cleanLabel, i)
		snapDir = filepath.Join(sp.SnapshotsDir, id)
	}

	if err := os.MkdirAll(snapDir, 0o700); err != nil {
		return Metadata{}, fmt.Errorf("create snapshot dir: %w", err)
	}

	cleanupOnErr := func() {
		_ = os.RemoveAll(snapDir)
	}

	// 1. Capture DB snapshot.
	if strings.EqualFold(manifest.DBMode, "sqlite") {
		srcDB := sites.ResolveSQLiteDBPath(sp.PublicDir)
		if _, err := os.Stat(srcDB); err != nil {
			cleanupOnErr()
			return Metadata{}, ipc.NewError(
				ipc.CodeInternalError,
				fmt.Sprintf("SQLite database file not found at %s.", srcDB),
				"Verify the site is properly initialized before snapshotting.",
				false,
			)
		}
		dstDB := filepath.Join(snapDir, "database.sqlite")
		if err := copyFileAtomic(srcDB, dstDB); err != nil {
			cleanupOnErr()
			return Metadata{}, fmt.Errorf("copy sqlite database: %w", err)
		}
	} else {
		sec, err := sites.LoadSiteDBSecrets(sp.SecretsFile)
		if err != nil {
			cleanupOnErr()
			return Metadata{}, fmt.Errorf("load site DB credentials: %w", err)
		}
		if err := dumpMariaDB(ctx, paths, manifest.DBVersion, mariadbPort, sec.DBUser, sec.DBPassword, sec.DBName, filepath.Join(snapDir, "database.sql")); err != nil {
			cleanupOnErr()
			return Metadata{}, err
		}
	}

	// 2. Optional --files snapshot: zip wp-content minus uploads, cache, et-cache, sqlite files, debug.log, and NTFS junctions!
	if includeFiles {
		wpContent := filepath.Join(sp.PublicDir, "wp-content")
		zipPath := filepath.Join(snapDir, "wp-content.zip")
		if err := zipWPContentSafe(wpContent, zipPath); err != nil {
			cleanupOnErr()
			return Metadata{}, fmt.Errorf("archive wp-content files: %w", err)
		}
	}

	meta := Metadata{
		ID:            id,
		Slug:          manifest.Slug,
		Label:         cleanLabel,
		Kind:          kind,
		DBMode:        manifest.DBMode,
		DBVersion:     manifest.DBVersion,
		IncludesFiles: includeFiles,
		CreatedAt:     now.Format(time.RFC3339),
	}
	meta.SizeBytes = dirSize(snapDir)

	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		cleanupOnErr()
		return Metadata{}, err
	}
	if err := os.WriteFile(filepath.Join(snapDir, "snapshot.json"), raw, 0o600); err != nil {
		cleanupOnErr()
		return Metadata{}, err
	}
	meta.SizeBytes = dirSize(snapDir)

	if kind == "auto" {
		_, _, _ = PruneAuto(sp, MaxAutoSnapshotsPerSite)
	}
	return meta, nil
}

// List returns all snapshots for a site ordered newest-first.
func List(sp config.SitePaths) ([]Metadata, error) {
	entries, err := os.ReadDir(sp.SnapshotsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Metadata
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		snapDir := filepath.Join(sp.SnapshotsDir, ent.Name())
		metaPath := filepath.Join(snapDir, "snapshot.json")
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var m Metadata
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		m.SizeBytes = dirSize(snapDir)
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out, nil
}

// TotalBytes returns total disk size of all snapshots for a site.
func TotalBytes(sp config.SitePaths) int64 {
	return dirSize(sp.SnapshotsDir)
}

// CountManual returns the number of manual snapshots stored for a site.
func CountManual(sp config.SitePaths) int {
	list, _ := List(sp)
	n := 0
	for _, m := range list {
		if m.Kind == "manual" {
			n++
		}
	}
	return n
}

// Restore restores a site's database (and wp-content if included) from snapshot id.
func Restore(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	sp config.SitePaths,
	mariadbPort int,
	id string,
) (Metadata, error) {
	snapDir, meta, err := resolveSnapshot(sp, id)
	if err != nil {
		return Metadata{}, err
	}

	if strings.EqualFold(manifest.DBMode, "sqlite") {
		srcDB := filepath.Join(snapDir, "database.sqlite")
		if _, err := os.Stat(srcDB); err != nil {
			return Metadata{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Snapshot %q does not contain a SQLite database.", id), "Verify DB mode matches the snapshot.", false)
		}
		dstDB := sites.ResolveSQLiteDBPath(sp.PublicDir)
		if err := os.MkdirAll(filepath.Dir(dstDB), 0o700); err != nil {
			return Metadata{}, err
		}
		_ = os.Remove(dstDB + "-wal")
		_ = os.Remove(dstDB + "-shm")
		if err := copyFileAtomic(srcDB, dstDB); err != nil {
			return Metadata{}, fmt.Errorf("restore sqlite database: %w", err)
		}
	} else {
		sqlPath := filepath.Join(snapDir, "database.sql")
		if _, err := os.Stat(sqlPath); err != nil {
			return Metadata{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Snapshot %q does not contain database.sql.", id), "Verify DB mode matches the snapshot.", false)
		}
		sec, err := sites.LoadSiteDBSecrets(sp.SecretsFile)
		if err != nil {
			return Metadata{}, fmt.Errorf("load site DB credentials: %w", err)
		}
		if err := importMariaDBSQLFile(ctx, paths, manifest.DBVersion, mariadbPort, sec.DBUser, sec.DBPassword, sec.DBName, sqlPath); err != nil {
			return Metadata{}, err
		}
	}

	if meta.IncludesFiles {
		zipPath := filepath.Join(snapDir, "wp-content.zip")
		if _, err := os.Stat(zipPath); err == nil {
			if err := extractWPContentZipSafe(zipPath, filepath.Join(sp.PublicDir, "wp-content")); err != nil {
				return Metadata{}, fmt.Errorf("restore wp-content files: %w", err)
			}
		}
	}

	return meta, nil
}

// Delete removes a single snapshot directory cleanly and returns freed bytes.
func Delete(sp config.SitePaths, id string) (Metadata, int64, error) {
	snapDir, meta, err := resolveSnapshot(sp, id)
	if err != nil {
		return Metadata{}, 0, err
	}
	sz := dirSize(snapDir)
	if err := os.RemoveAll(snapDir); err != nil {
		return Metadata{}, 0, fmt.Errorf("delete snapshot %s: %w", id, err)
	}
	return meta, sz, nil
}

// PruneAuto enforces keep auto-snapshots per site (never deleting manual snapshots).
// Returns (removedCount, freedBytes, error).
func PruneAuto(sp config.SitePaths, keep int) (int, int64, error) {
	if keep < 0 {
		keep = MaxAutoSnapshotsPerSite
	}
	all, err := List(sp)
	if err != nil {
		return 0, 0, err
	}
	var autos []Metadata
	for _, m := range all {
		if m.Kind == "auto" {
			autos = append(autos, m)
		}
	}
	removed := 0
	var freed int64
	for i := keep; i < len(autos); i++ {
		snapDir := filepath.Join(sp.SnapshotsDir, autos[i].ID)
		sz := dirSize(snapDir)
		if err := os.RemoveAll(snapDir); err == nil {
			removed++
			freed += sz
		}
	}
	return removed, freed, nil
}

func resolveSnapshot(sp config.SitePaths, id string) (string, Metadata, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", Metadata{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid snapshot ID %q.", id), "Run `slpress snapshot list <slug>` to see available snapshot IDs.", false)
	}
	snapDir := filepath.Join(sp.SnapshotsDir, id)
	raw, err := os.ReadFile(filepath.Join(snapDir, "snapshot.json"))
	if err != nil {
		return "", Metadata{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Snapshot %q not found.", id), "Run `slpress snapshot list <slug>` to list valid snapshots.", false)
	}
	var meta Metadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return "", Metadata{}, fmt.Errorf("parse snapshot metadata: %w", err)
	}
	meta.SizeBytes = dirSize(snapDir)
	return snapDir, meta, nil
}

func dumpMariaDB(ctx context.Context, paths config.Paths, branch string, port int, user, password, dbName, outPath string) error {
	if branch == "" {
		branch = "11.4"
	}
	dumpExe := filepath.Join(paths.MariaDBDir, branch, "bin", "mariadb-dump.exe")
	if _, err := os.Stat(dumpExe); err != nil {
		return ipc.NewError(ipc.CodeRuntimeMissing, fmt.Sprintf("mariadb-dump.exe not found at %s.", dumpExe), "Run `slpress init` to restore MariaDB binaries.", false)
	}
	outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer outFile.Close()

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, dumpExe,
		"--protocol=TCP",
		"--host=127.0.0.1",
		fmt.Sprintf("--port=%d", port),
		"--user="+user,
		"--single-transaction",
		"--add-drop-table",
		"--routines",
		"--triggers",
		"--default-character-set=utf8mb4",
		dbName,
	)
	cmd.Stdout = outFile
	cmd.Stderr = &stderr
	cmd.Env = supervisor.MergeEnv(os.Environ(), map[string]string{
		"MYSQL_PWD": password,
		"TEMP":      paths.TmpMariaDB,
		"TMP":       paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mariadb-dump failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func importMariaDBSQLFile(ctx context.Context, paths config.Paths, branch string, port int, user, password, dbName, sqlPath string) error {
	if branch == "" {
		branch = "11.4"
	}
	cliExe := filepath.Join(paths.MariaDBDir, branch, "bin", "mariadb.exe")
	if _, err := os.Stat(cliExe); err != nil {
		return ipc.NewError(ipc.CodeRuntimeMissing, fmt.Sprintf("mariadb.exe not found at %s.", cliExe), "Run `slpress init` to restore MariaDB binaries.", false)
	}
	inFile, err := os.Open(sqlPath)
	if err != nil {
		return err
	}
	defer inFile.Close()

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, cliExe,
		"--protocol=TCP",
		"--host=127.0.0.1",
		fmt.Sprintf("--port=%d", port),
		"--user="+user,
		"--default-character-set=utf8mb4",
		dbName,
	)
	cmd.Stdin = inFile
	cmd.Stderr = &stderr
	cmd.Env = supervisor.MergeEnv(os.Environ(), map[string]string{
		"MYSQL_PWD": password,
		"TEMP":      paths.TmpMariaDB,
		"TMP":       paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mariadb import failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// zipWPContentSafe archives wp-content excluding uploads/, cache/, et-cache/, debug.log*, database/.ht.sqlite*,
// and NEVER descending into mounted NTFS junctions.
func zipWPContentSafe(wpContentDir, zipPath string) error {
	zf, err := os.OpenFile(zipPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(zf)

	walkErr := filepath.WalkDir(wpContentDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == wpContentDir {
			return nil
		}
		rel, err := filepath.Rel(wpContentDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		lower := strings.ToLower(relSlash)

		// Skip NTFS junctions/reparse points completely!
		if isRP, _ := sites.IsReparsePoint(p); isRP {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		// Exclude uploads, caches, logs, and sqlite live db files.
		if d.IsDir() {
			if lower == "uploads" || lower == "cache" || lower == "et-cache" || lower == "upgrade" || lower == "database" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(lower, "debug.log") {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Name = relSlash
		hdr.Method = zip.Deflate
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, src)
		_ = src.Close()
		return copyErr
	})

	closeZ := zw.Close()
	closeF := zf.Close()
	if walkErr != nil {
		return walkErr
	}
	if closeZ != nil {
		return closeZ
	}
	return closeF
}

func extractWPContentZipSafe(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)
	for _, f := range zr.File {
		rel := filepath.FromSlash(f.Name)
		target := filepath.Join(destDir, rel)
		if !strings.HasPrefix(filepath.Clean(target), cleanDest) {
			return fmt.Errorf("zip-slip blocked: %s", f.Name)
		}
		// Never overwrite into a mounted NTFS junction.
		if isInsideReparsePoint(destDir, target) {
			continue
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func isInsideReparsePoint(root, target string) bool {
	cur := filepath.Clean(target)
	rootClean := filepath.Clean(root)
	for cur != rootClean && len(cur) > len(rootClean) {
		if isRP, _ := sites.IsReparsePoint(cur); isRP {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

func copyFileAtomic(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func sanitizeLabel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '.' {
			b.WriteByte('-')
		}
		if b.Len() >= 32 {
			break
		}
	}
	return strings.Trim(b.String(), "-_")
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// IsRiskyWPCLIWrite returns (isRisky, needsFilesSnapshot, autoLabel) for a WP-CLI args slice.
func IsRiskyWPCLIWrite(args []string) (bool, bool, string) {
	if len(args) < 2 {
		return false, false, ""
	}
	c0 := strings.ToLower(strings.TrimSpace(args[0]))
	c1 := strings.ToLower(strings.TrimSpace(args[1]))
	switch c0 {
	case "plugin", "theme":
		switch c1 {
		case "install", "update", "delete":
			return true, true, "auto-wp-" + c0 + "-" + c1
		case "activate", "deactivate":
			return true, false, "auto-wp-" + c0 + "-" + c1
		}
	case "option":
		if c1 == "update" || c1 == "delete" || c1 == "add" || c1 == "patch" {
			return true, false, "auto-wp-option-" + c1
		}
	case "search-replace":
		return true, false, "auto-wp-search-replace"
	case "db":
		if c1 == "import" || c1 == "reset" || c1 == "drop" || c1 == "clean" {
			return true, false, "auto-wp-db-" + c1
		}
	case "core":
		if c1 == "update" || c1 == "update-db" {
			return true, false, "auto-wp-core-" + c1
		}
	}
	return false, false, ""
}
