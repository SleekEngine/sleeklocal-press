//go:build windows

package sites

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

const DefaultLogsMaxBytes = 32 * 1024

// LogEntry represents tailed log output for one log file.
type LogEntry struct {
	Source    string `json:"source"`
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	Lines     int    `json:"lines"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
}

// TailSiteLogs reads the last tailLines of debug.log, php-error.log, and/or caddy-error.log
// capped at maxBytes (default 32 KB).
func TailSiteLogs(paths config.Paths, sp config.SitePaths, source string, tailLines int, maxBytes int) ([]LogEntry, error) {
	return TailSiteLogsFiltered(paths, sp, source, "", tailLines, maxBytes)
}

// TailSiteLogsFiltered reads tailed logs with an optional severity filter (error, warning, notice, fatal, all).
func TailSiteLogsFiltered(paths config.Paths, sp config.SitePaths, source string, severity string, tailLines int, maxBytes int) ([]LogEntry, error) {
	if tailLines <= 0 {
		tailLines = 50
	}
	if tailLines > 1000 {
		tailLines = 1000
	}
	if maxBytes <= 0 {
		maxBytes = DefaultLogsMaxBytes
	}

	source = strings.ToLower(strings.TrimSpace(source))
	if source == "" {
		source = "all"
	}

	type target struct {
		name string
		path string
	}
	var targets []target
	switch source {
	case "debug":
		targets = []target{{name: "debug", path: filepath.Join(sp.PublicDir, "wp-content", "debug.log")}}
	case "php":
		targets = []target{{name: "php", path: sp.PHPErrorLog}}
	case "caddy":
		targets = []target{{name: "caddy", path: filepath.Join(paths.LogsDir, "caddy-error.log")}}
	case "all":
		targets = []target{
			{name: "debug", path: filepath.Join(sp.PublicDir, "wp-content", "debug.log")},
			{name: "php", path: sp.PHPErrorLog},
			{name: "caddy", path: filepath.Join(paths.LogsDir, "caddy-error.log")},
		}
	default:
		return nil, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unknown log source %q (expected debug, php, caddy, or all).", source),
			"Use `slpress logs <slug> [--source debug|php|caddy|all] [--tail 50]`.",
			false,
		)
	}

	out := make([]LogEntry, 0, len(targets))
	for _, t := range targets {
		entry := LogEntry{
			Source: t.name,
			Path:   t.path,
		}
		raw, err := readTailBytes(t.path, maxBytes*2)
		if err != nil {
			if os.IsNotExist(err) {
				out = append(out, entry)
				continue
			}
			return nil, fmt.Errorf("read %s log %s: %w", t.name, t.path, err)
		}
		entry.Exists = true
		norm := strings.ReplaceAll(string(raw), "\r\n", "\n")
		allLines := strings.Split(strings.TrimRight(norm, "\n"), "\n")
		if len(allLines) == 1 && allLines[0] == "" {
			allLines = nil
		}
		if sev := strings.ToLower(strings.TrimSpace(severity)); sev != "" && sev != "all" {
			filtered := make([]string, 0, len(allLines))
			for _, ln := range allLines {
				if matchesLogSeverity(ln, sev) {
					filtered = append(filtered, ln)
				}
			}
			allLines = filtered
		}
		if len(allLines) > tailLines {
			allLines = allLines[len(allLines)-tailLines:]
		}
		joined := strings.Join(allLines, "\n")
		truncated := false
		if len(joined) > maxBytes {
			joined = "... [output truncated]\n" + joined[len(joined)-maxBytes:]
			truncated = true
		}
		entry.Lines = len(allLines)
		entry.Content = joined
		entry.Truncated = truncated
		out = append(out, entry)
	}
	return out, nil
}

func readTailBytes(path string, maxRead int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	sz := fi.Size()
	if sz <= int64(maxRead) {
		return os.ReadFile(path)
	}
	if _, err := f.Seek(sz-int64(maxRead), 0); err != nil {
		return nil, err
	}
	buf := make([]byte, maxRead)
	n, err := f.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

func matchesLogSeverity(line, severity string) bool {
	l := strings.ToLower(line)
	switch severity {
	case "fatal":
		return strings.Contains(l, "fatal") || strings.Contains(l, "parse error") || strings.Contains(l, "uncaught")
	case "error":
		return strings.Contains(l, "error") || strings.Contains(l, "fatal") || strings.Contains(l, "exception") || strings.Contains(l, "\"level\":\"error\"")
	case "warning", "warn":
		return strings.Contains(l, "warning") || strings.Contains(l, "\"level\":\"warn\"")
	case "notice":
		return strings.Contains(l, "notice") || strings.Contains(l, "deprecated")
	default:
		return strings.Contains(l, severity)
	}
}

