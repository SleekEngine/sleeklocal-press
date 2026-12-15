//go:build windows

package sites

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

var (
	mountNameRe     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
	wpPluginHeaderRe = regexp.MustCompile(`(?im)^[\s\*#]*plugin\s+name\s*:\s*\S`)
)

// ValidateMountSourceDir refuses dangerous directories (%USERPROFILE% root, drive roots,
// Windows system/program/AppData dirs, and dot-folders such as .ssh or .aws) and verifies
// that plugin folders contain a PHP file with a WordPress "Plugin Name:" header and theme
// folders contain style.css.
func ValidateMountSourceDir(absSource, mountType string) error {
	clean := filepath.Clean(absSource)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		clean = filepath.Clean(resolved)
	}

	// Refuse drive roots (e.g. C:\, D:\).
	if filepath.Dir(clean) == clean {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Refusing to mount drive root %q.", clean),
			"Point to a specific WordPress plugin or theme folder.",
			false,
		)
	}

	// Refuse %USERPROFILE% root itself.
	if up := strings.TrimSpace(os.Getenv("USERPROFILE")); up != "" {
		if strings.EqualFold(clean, filepath.Clean(up)) {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Refusing to mount user profile root %q.", clean),
				"Mount a specific WordPress plugin or theme subdirectory instead.",
				false,
			)
		}
	}

	// Refuse Windows system, Program Files, ProgramData, and AppData trees.
	// During `go test`, exempt os.TempDir() if it resides under %LOCALAPPDATA%\Temp.
	inTestTemp := false
	if testing.Testing() {
		if td, err := filepath.Abs(os.TempDir()); err == nil {
			if resolvedTD, rErr := filepath.EvalSymlinks(td); rErr == nil && resolvedTD != "" {
				td = resolvedTD
			}
			inTestTemp = isSameOrSubpath(clean, filepath.Clean(td))
		}
	}
	blockedRoots := []string{
		os.Getenv("SystemRoot"),
		os.Getenv("WINDIR"),
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		os.Getenv("ProgramData"),
		os.Getenv("APPDATA"),
		os.Getenv("LOCALAPPDATA"),
	}
	for _, root := range blockedRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		cleanRoot := filepath.Clean(root)
		if isSameOrSubpath(clean, cleanRoot) {
			if inTestTemp && strings.EqualFold(cleanRoot, filepath.Clean(os.Getenv("LOCALAPPDATA"))) {
				continue
			}
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Refusing to mount system or application-data directory %q.", clean),
				"Move your WordPress plugin or theme into a regular development workspace folder.",
				false,
			)
		}
	}

	// Refuse dot-folders (.ssh, .aws, .gnupg, .git, etc.) anywhere in the path.
	// During `go test`, strip the os.TempDir() prefix so tests running under `.local\toolchain\gotmp`
	// still enforce dot-folder refusal on any test-created path (e.g. `<tmp>\.ssh`).
	checkRel := strings.TrimPrefix(clean, filepath.VolumeName(clean))
	if inTestTemp {
		if td, err := filepath.Abs(os.TempDir()); err == nil {
			if resolvedTD, rErr := filepath.EvalSymlinks(td); rErr == nil && resolvedTD != "" {
				td = resolvedTD
			}
			if rel, rErr := filepath.Rel(filepath.Clean(td), clean); rErr == nil {
				checkRel = rel
			}
		}
	}
	for _, seg := range strings.Split(filepath.ToSlash(checkRel), "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if strings.HasPrefix(seg, ".") {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Refusing to mount hidden dot-folder path %q (segment %q).", clean, seg),
				"Dot-folders such as .ssh, .aws, or .git cannot be mounted into WordPress sites.",
				false,
			)
		}
	}

	// Require valid WordPress plugin or theme markers.
	switch mountType {
	case "plugin":
		if !hasWordPressPluginHeader(clean) {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Directory %q does not appear to be a WordPress plugin (no top-level .php file with a 'Plugin Name:' header).", clean),
				"Ensure the folder contains a main .php file with a standard WordPress `Plugin Name:` header comment.",
				false,
			)
		}
	case "theme":
		stylePath := filepath.Join(clean, "style.css")
		fi, err := os.Stat(stylePath)
		if err != nil || fi.IsDir() {
			return ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("Directory %q does not appear to be a WordPress theme (missing style.css).", clean),
				"Ensure the theme folder contains a valid `style.css` file.",
				false,
			)
		}
	}
	return nil
}

func isSameOrSubpath(path, root string) bool {
	p := strings.ToLower(filepath.Clean(path))
	r := strings.ToLower(filepath.Clean(root))
	if p == r {
		return true
	}
	if !strings.HasSuffix(r, string(filepath.Separator)) {
		r += string(filepath.Separator)
	}
	return strings.HasPrefix(p, r)
}

func hasWordPressPluginHeader(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".php") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, ent.Name()))
		if err != nil {
			continue
		}
		// WordPress reads the first 8 KiB of plugin files when scanning headers.
		buf, _ := io.ReadAll(io.LimitReader(f, 8192))
		_ = f.Close()
		if wpPluginHeaderRe.Match(buf) {
			return true
		}
	}
	return false
}

// ValidateMountName ensures a plugin/theme folder name is safe and free of path traversal or Windows reserved names.
func ValidateMountName(name string) error {
	name = strings.TrimSpace(name)
	if !mountNameRe.MatchString(name) || strings.Contains(name, "..") {
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid mount name %q.", name),
			"Use 1-64 alphanumeric characters, hyphens, underscores, or dots (starting with a letter or digit).",
			false,
		)
	}
	lower := strings.ToLower(name)
	switch lower {
	case "con", "prn", "aux", "nul",
		"com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9",
		"lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9":
		return ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Mount name %q is a reserved Windows device name.", name),
			"Choose another name via `--as <name>`.",
			false,
		)
	}
	return nil
}

// MountLocalDir mounts localDir into a site's wp-content/plugins/<name> or wp-content/themes/<name>
// using an NTFS Directory Junction (zero Admin/UAC required) and persists it in sleek.site.toml.
func MountLocalDir(sp config.SitePaths, manifest *config.SiteManifest, localDir, mountType, asName string) (config.MountRecord, error) {
	if manifest.Protected {
		return config.MountRecord{}, ipc.NewError(
			ipc.CodeProtectedSiteBlocked,
			fmt.Sprintf("Site %q is protected; mounting directories is refused.", manifest.Slug),
			fmt.Sprintf("Unlock manually with `slpress protect %s off` if you intend to modify this site.", manifest.Slug),
			false,
		)
	}

	mountType = strings.ToLower(strings.TrimSpace(mountType))
	if mountType == "" {
		mountType = "plugin"
	}
	if mountType != "plugin" && mountType != "theme" {
		return config.MountRecord{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Invalid mount type %q (expected plugin or theme).", mountType),
			"Use `--type plugin` or `--type theme`.",
			false,
		)
	}

	absSource, err := filepath.Abs(strings.TrimSpace(localDir))
	if err != nil {
		return config.MountRecord{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid local directory: %v", err), "Provide an existing directory path.", false)
	}
	fi, err := os.Stat(absSource)
	if err != nil || !fi.IsDir() {
		return config.MountRecord{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Local directory %q does not exist or is not a directory.", absSource),
			"Provide an existing local plugin or theme directory.",
			false,
		)
	}
	if err := ValidateMountSourceDir(absSource, mountType); err != nil {
		return config.MountRecord{}, err
	}

	name := strings.TrimSpace(asName)
	if name == "" {
		name = filepath.Base(absSource)
	}
	if err := ValidateMountName(name); err != nil {
		return config.MountRecord{}, err
	}

	for _, existing := range manifest.Mounts {
		if strings.EqualFold(existing.Name, name) && existing.Type == mountType {
			return config.MountRecord{}, ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("A %s mount named %q already exists on site %q.", mountType, name, manifest.Slug),
				fmt.Sprintf("Run `slpress unmount %s %s` first or specify a different `--as <name>`.", manifest.Slug, name),
				false,
			)
		}
	}

	subDir := "plugins"
	if mountType == "theme" {
		subDir = "themes"
	}
	targetPath := filepath.Join(sp.PublicDir, "wp-content", subDir, name)
	if _, err := os.Lstat(targetPath); err == nil {
		return config.MountRecord{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Target path %s already exists.", targetPath),
			"Choose a different `--as <name>` or remove the existing folder first.",
			false,
		)
	}

	if err := CreateJunction(targetPath, absSource); err != nil {
		return config.MountRecord{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Failed to create NTFS junction %s -> %s: %v", targetPath, absSource, err),
			"Verify that both paths reside on NTFS volumes and the parent directory is writable.",
			false,
		)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	rec := config.MountRecord{
		Name:       name,
		Type:       mountType,
		SourceDir:  absSource,
		TargetPath: targetPath,
		CreatedAt:  now,
	}
	manifest.Mounts = append(manifest.Mounts, rec)
	manifest.UpdatedAt = now
	if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
		_ = RemoveJunctionOnly(targetPath)
		return config.MountRecord{}, err
	}
	return rec, nil
}

// UnmountLocalDir removes ONLY the NTFS directory junction for mount name and updates sleek.site.toml.
// External source directories are NEVER modified or deleted.
func UnmountLocalDir(sp config.SitePaths, manifest *config.SiteManifest, name string) (config.MountRecord, error) {
	if manifest.Protected {
		return config.MountRecord{}, ipc.NewError(
			ipc.CodeProtectedSiteBlocked,
			fmt.Sprintf("Site %q is protected; unmounting directories is refused.", manifest.Slug),
			fmt.Sprintf("Unlock manually with `slpress protect %s off` if you intend to modify this site.", manifest.Slug),
			false,
		)
	}
	if err := ValidateMountName(name); err != nil {
		return config.MountRecord{}, err
	}

	idx := -1
	for i, m := range manifest.Mounts {
		if strings.EqualFold(m.Name, name) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return config.MountRecord{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Mount %q not found on site %q.", name, manifest.Slug),
			fmt.Sprintf("Run `slpress status %s` to inspect active mounts.", manifest.Slug),
			false,
		)
	}

	rec := manifest.Mounts[idx]
	if err := RemoveJunctionOnly(rec.TargetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return config.MountRecord{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Failed to unlink junction %s: %v", rec.TargetPath, err),
			"Verify no process is locking the junction directory and retry.",
			true,
		)
	}

	manifest.Mounts = append(manifest.Mounts[:idx], manifest.Mounts[idx+1:]...)
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := config.SaveSiteManifest(sp.ManifestFile, *manifest); err != nil {
		return config.MountRecord{}, err
	}
	return rec, nil
}
