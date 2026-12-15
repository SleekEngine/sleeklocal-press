//go:build windows

package sites

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strings"
)

// StripMariaDBSandboxDirective removes MariaDB 11.4+'s leading
// `/*M!999999\- enable the sandbox mode */` line (with optional UTF-8 BOM)
// so exported database.sql dumps import cleanly on standard MySQL hosts.
func StripMariaDBSandboxDirective(raw []byte) []byte {
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	idx := bytes.IndexByte(trimmed, '\n')
	var firstLine []byte
	var rest []byte
	if idx >= 0 {
		firstLine = trimmed[:idx]
		rest = trimmed[idx+1:]
	} else {
		firstLine = trimmed
		rest = nil
	}
	lineStr := strings.TrimSpace(string(bytes.TrimSuffix(firstLine, []byte{'\r'})))
	if isMariaDBSandboxLine(lineStr) {
		return rest
	}
	return raw
}

func isMariaDBSandboxLine(line string) bool {
	if line == "" {
		return false
	}
	lower := strings.ToLower(line)
	return (strings.HasPrefix(lower, "/*m!999999") || strings.HasPrefix(lower, "/*!999999")) &&
		strings.Contains(lower, "sandbox mode")
}

// stripMariaDBSandboxFile strips the leading MariaDB 11.4 sandbox-mode line from sqlPath
// in a streaming fashion so large database dumps never exhaust memory.
func stripMariaDBSandboxFile(sqlPath string) error {
	src, err := os.Open(sqlPath)
	if err != nil {
		return err
	}
	br := bufio.NewReaderSize(src, 64*1024)
	firstLine, readErr := br.ReadBytes('\n')
	if readErr != nil && readErr != io.EOF {
		_ = src.Close()
		return readErr
	}
	checkLine := bytes.TrimPrefix(firstLine, []byte{0xEF, 0xBB, 0xBF})
	lineStr := strings.TrimSpace(string(bytes.TrimRight(checkLine, "\r\n")))
	if !isMariaDBSandboxLine(lineStr) {
		_ = src.Close()
		return nil
	}

	tmpPath := sqlPath + ".nosandbox"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = src.Close()
		return err
	}
	if _, copyErr := io.Copy(dst, br); copyErr != nil {
		_ = dst.Close()
		_ = src.Close()
		_ = os.Remove(tmpPath)
		return copyErr
	}
	if closeErr := dst.Close(); closeErr != nil {
		_ = src.Close()
		_ = os.Remove(tmpPath)
		return closeErr
	}
	_ = src.Close()
	if err := os.Rename(tmpPath, sqlPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
