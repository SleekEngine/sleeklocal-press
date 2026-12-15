//go:build windows

package sites

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

const (
	// MaxReadOnlyQueryRows caps db_query_readonly responses at 200 rows.
	MaxReadOnlyQueryRows = 200
)

var (
	forbiddenReadOnlySQLRe = regexp.MustCompile(`(?i)\b(INTO\s+OUTFILE|INTO\s+DUMPFILE|LOAD_FILE|INSERT|UPDATE|DELETE|REPLACE|DROP|ALTER|CREATE|TRUNCATE|GRANT|REVOKE|SET|LOCK|UNLOCK|CALL|PREPARE|EXECUTE|ATTACH|DETACH|PRAGMA\s+\w+\s*=)\b`)
	allowedReadOnlyStartRe = regexp.MustCompile(`(?i)^\s*(SELECT|SHOW|DESCRIBE|DESC|EXPLAIN|WITH)\b`)
)

// ValidateReadOnlySQL performs fail-closed validation on a read-only SQL query
// (defense in depth on top of MariaDB's SELECT-only sleek_<slug>_ro user and SQLite mode=ro).
func ValidateReadOnlySQL(sqlText string) (string, error) {
	cleaned := strings.TrimSpace(sqlText)
	// Strip leading SQL comments safely.
	for {
		if strings.HasPrefix(cleaned, "--") {
			if idx := strings.IndexByte(cleaned, '\n'); idx >= 0 {
				cleaned = strings.TrimSpace(cleaned[idx+1:])
				continue
			}
			cleaned = ""
			break
		}
		if strings.HasPrefix(cleaned, "/*") {
			if idx := strings.Index(cleaned, "*/"); idx >= 0 {
				cleaned = strings.TrimSpace(cleaned[idx+2:])
				continue
			}
			return "", ipc.NewError(ipc.CodeInvalidArgument, "Unterminated SQL block comment.", "Provide a single valid SELECT/SHOW/DESCRIBE/EXPLAIN query.", false)
		}
		break
	}
	cleaned = strings.TrimRight(cleaned, " \t\r\n;")
	if cleaned == "" {
		return "", ipc.NewError(ipc.CodeInvalidArgument, "Empty SQL query.", "Provide a single read-only SELECT query.", false)
	}
	// Reject multi-statement queries (semicolon outside quotes).
	if hasUnquotedSemicolon(cleaned) {
		return "", ipc.NewError(ipc.CodeInvalidArgument, "Multiple SQL statements are not allowed in db_query_readonly.", "Send one SELECT/SHOW/DESCRIBE/EXPLAIN statement per call.", false)
	}
	if !allowedReadOnlyStartRe.MatchString(cleaned) {
		return "", ipc.NewError(ipc.CodeInvalidArgument, "Only read-only queries (SELECT, SHOW, DESCRIBE, EXPLAIN, WITH) are permitted.", "Use wp_cli or a snapshot-protected workflow for writes.", false)
	}
	if forbiddenReadOnlySQLRe.MatchString(cleaned) {
		return "", ipc.NewError(ipc.CodeInvalidArgument, "Mutating or file-access SQL keywords are forbidden in db_query_readonly.", "Provide a strictly read-only SELECT query.", false)
	}
	return cleaned, nil
}

func hasUnquotedSemicolon(s string) bool {
	var inSingle, inDouble, inBacktick bool
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && (inSingle || inDouble) {
			escaped = true
			continue
		}
		switch c {
		case '\'':
			if !inDouble && !inBacktick {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle && !inBacktick {
				inDouble = !inDouble
			}
		case '`':
			if !inSingle && !inDouble {
				inBacktick = !inBacktick
			}
		case ';':
			if !inSingle && !inDouble && !inBacktick {
				return true
			}
		}
	}
	return false
}

// QueryMariaDBReadOnly executes a SELECT-only query strictly using the site's dedicated
// sleek_<slug>_ro MariaDB user (SELECT-only, no FILE, WITH MAX_STATEMENT_TIME 5).
func QueryMariaDBReadOnly(
	ctx context.Context,
	paths config.Paths,
	manifest config.SiteManifest,
	sp config.SitePaths,
	mariadbPort int,
	sqlText string,
	limit int,
) (ipc.SiteDBQueryResult, error) {
	cleaned, err := ValidateReadOnlySQL(sqlText)
	if err != nil {
		return ipc.SiteDBQueryResult{}, err
	}
	if limit <= 0 || limit > MaxReadOnlyQueryRows {
		limit = MaxReadOnlyQueryRows
	}

	sec, err := LoadSiteDBSecrets(sp.SecretsFile)
	if err != nil {
		return ipc.SiteDBQueryResult{}, fmt.Errorf("load site RO credentials: %w", err)
	}
	if sec.DBROUser == "" || sec.DBROPassword == "" {
		return ipc.SiteDBQueryResult{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("Site %q is missing read-only MariaDB credentials.", manifest.Slug),
			"Re-provision the site or check .secrets.dpapi.",
			false,
		)
	}

	branch := manifest.DBVersion
	if branch == "" {
		branch = "11.4"
	}
	mariadbExe := filepath.Join(paths.MariaDBDir, branch, "bin", "mariadb.exe")
	if _, err := os.Stat(mariadbExe); err != nil {
		return ipc.SiteDBQueryResult{}, ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("mariadb.exe not found at %s.", mariadbExe),
			"Run `slpress init` to restore MariaDB binaries.",
			false,
		)
	}

	qCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	startT := time.Now()
	cmd := exec.CommandContext(qCtx, mariadbExe,
		"--protocol=TCP",
		"--host=127.0.0.1",
		fmt.Sprintf("--port=%d", mariadbPort),
		"--user="+sec.DBROUser,
		"--batch",
		"--default-character-set=utf8mb4",
		sec.DBName,
	)
	cmd.Stdin = strings.NewReader(cleaned + ";\n")
	cmd.Env = supervisor.MergeEnv(os.Environ(), map[string]string{
		"MYSQL_PWD": sec.DBROPassword,
		"TEMP":      paths.TmpMariaDB,
		"TMP":       paths.TmpMariaDB,
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	if runErr := cmd.Run(); runErr != nil {
		durMs := time.Since(startT).Milliseconds()
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errors.Is(qCtx.Err(), context.DeadlineExceeded) || strings.Contains(strings.ToLower(errMsg), "max_statement_time") {
			return ipc.SiteDBQueryResult{}, ipc.NewError(
				ipc.CodeTimeout,
				fmt.Sprintf("Read-only query exceeded 5s execution limit (%dms): %s", durMs, errMsg),
				"Add a LIMIT clause or narrow the WHERE filter.",
				true,
			)
		}
		return ipc.SiteDBQueryResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("MariaDB read-only query failed: %s", errMsg),
			"Verify table names and SQL syntax (only SELECT queries on this site's database are permitted).",
			false,
		)
	}

	columns, rows, truncated := parseMariaDBBatchTSV(stdoutBuf.Bytes(), limit)
	redacted := false
	if !manifest.AllowAISecrets {
		knownSecrets := CollectSiteKnownSecrets(paths, manifest.Slug)
		if RedactDBRowsWithKnownSecrets(columns, rows, knownSecrets) > 0 {
			redacted = true
		}
	}

	res := ipc.SiteDBQueryResult{
		Slug:       manifest.Slug,
		DBMode:     "mariadb",
		Columns:    columns,
		Rows:       rows,
		RowCount:   len(rows),
		Truncated:  truncated,
		Redacted:   redacted,
		DurationMs: time.Since(startT).Milliseconds(),
	}
	if redacted {
		res.RedactionHint = RedactionHintText
	}
	return res, nil
}

func parseMariaDBBatchTSV(raw []byte, limit int) ([]string, []map[string]any, bool) {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	if !sc.Scan() {
		return []string{}, []map[string]any{}, false
	}
	headerLine := strings.TrimRight(sc.Text(), "\r")
	if headerLine == "" {
		return []string{}, []map[string]any{}, false
	}
	columns := strings.Split(headerLine, "\t")
	rows := make([]map[string]any, 0, 32)
	truncated := false

	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if len(rows) >= limit {
			truncated = true
			break
		}
		fields := strings.Split(line, "\t")
		row := make(map[string]any, len(columns))
		for i, col := range columns {
			if i >= len(fields) {
				row[col] = nil
				continue
			}
			val := fields[i]
			if val == "NULL" {
				row[col] = nil
			} else {
				row[col] = unescapeMariaDBBatchField(val)
			}
		}
		rows = append(rows, row)
	}
	return columns, rows, truncated
}

func unescapeMariaDBBatchField(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\':
				b.WriteByte('\\')
			case '0':
				b.WriteByte(0)
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
