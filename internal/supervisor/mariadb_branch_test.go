//go:build windows

package supervisor

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

func TestMariaDBEnsureRunningBlocksBranchSwitchWhenSitesActiveH5(t *testing.T) {
	paths := config.NewPaths(t.TempDir())
	cfg := config.DefaultGlobalConfig()
	mgr := NewMariaDBManager(paths, &cfg, nil, nil)

	// Simulate an active MariaDB 11.4 process.
	doneCh := make(chan error, 1)
	mgr.version = "11.4"
	mgr.port = 3307
	mgr.proc = &ManagedProcess{
		pid:  uint32(os.Getpid()),
		done: doneCh,
	}
	mgr.SetActiveSitesProvider(func(branch string) []string {
		if branch == "11.4" {
			return []string{"shop-a", "blog-b"}
		}
		return nil
	})

	// Requesting MariaDB 11.8 while 11.4 has active sites MUST fail closed without killing MariaDB!
	_, _, _, err := mgr.EnsureRunning(context.Background(), "11.8")
	if err == nil {
		t.Fatalf("expected EnsureRunning to fail closed when active sites run on MariaDB 11.4")
	}
	var apiErr *ipc.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != ipc.CodeSiteBusy {
		t.Fatalf("expected SITE_BUSY APIError, got: %v", err)
	}
	if !strings.Contains(apiErr.Message, "shop-a") || !strings.Contains(apiErr.Message, "blog-b") {
		t.Fatalf("expected error message to name running sites, got: %s", apiErr.Message)
	}
	if !strings.Contains(apiErr.Hint, "Stop sites using MariaDB 11.4 first") {
		t.Fatalf("expected plain-English stop hint, got: %s", apiErr.Hint)
	}
	if !mgr.proc.Running() || mgr.version != "11.4" {
		t.Fatalf("expected existing MariaDB 11.4 process to remain untouched")
	}
}
