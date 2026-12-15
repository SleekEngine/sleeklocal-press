//go:build windows

package main

import (
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/daemon"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

func TestUninstallExitCodes(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		data any
		err  error
		want int
	}{
		{
			name: "clean_uninstall_returns_0",
			cmd:  "uninstall",
			data: daemon.UninstallResult{CARemoved: true, CAStillTrusted: false},
			want: 0,
		},
		{
			name: "ca_already_absent_returns_0",
			cmd:  "uninstall",
			data: daemon.UninstallResult{CARemoved: false, CAStillTrusted: false},
			want: 0,
		},
		{
			name: "protected_site_blocked_returns_2",
			cmd:  "uninstall",
			err:  ipc.NewError(ipc.CodeProtectedSiteBlocked, "Protected site exists.", "Pass --keep-sites.", false),
			want: 2,
		},
		{
			name: "ca_still_trusted_returns_3",
			cmd:  "uninstall",
			data: daemon.UninstallResult{CARemoved: false, CAStillTrusted: true, CAPreservedCertPath: `D:\home\ca-recovery\root-abc.crt`},
			want: 3,
		},
		{
			name: "other_uninstall_error_returns_1",
			cmd:  "uninstall",
			err:  ipc.NewError(ipc.CodeInternalError, "remove SLPRESS_HOME failed", "Close open files.", false),
			want: 1,
		},
		{
			name: "protected_site_blocked_on_non_uninstall_cmd_returns_1",
			cmd:  "delete",
			err:  ipc.NewError(ipc.CodeProtectedSiteBlocked, "Protected site.", "Unlock first.", false),
			want: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := exitCodeForResult(tc.cmd, tc.data, tc.err)
			if got != tc.want {
				t.Fatalf("exitCodeForResult(%q) = %d, want %d", tc.cmd, got, tc.want)
			}
		})
	}
}
