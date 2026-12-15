//go:build windows

package ipc

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// IsInteractiveConsole reports whether the process stdin is attached to a genuine interactive
// Windows console TTY (returns false for pipes, redirected files, background tasks, and AI agents).
func IsInteractiveConsole() bool {
	h, err := windows.GetStdHandle(windows.STD_INPUT_HANDLE)
	if err != nil || h == 0 || h == windows.InvalidHandle {
		return false
	}
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return false
	}
	return true
}

// ReadInteractiveLine prints prompt to w and reads one trimmed line from stdin,
// refusing immediately if stdin is not an interactive Windows console TTY.
func ReadInteractiveLine(w io.Writer, prompt string) (string, error) {
	if !IsInteractiveConsole() {
		return "", NewError(
			CodeHumanConfirmRequired,
			"Interactive human terminal (TTY) confirmation is required; non-interactive/piped execution is refused.",
			"Run this command directly in an interactive Windows terminal.",
			false,
		)
	}
	if w != nil && prompt != "" {
		_, _ = fmt.Fprint(w, prompt)
	}
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
