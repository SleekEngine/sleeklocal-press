//go:build windows

package ipc

import (
	"testing"
	"time"
)

func TestTimeoutForOpH6(t *testing.T) {
	heavyOps := []string{OpSiteWP, OpSiteCreate, OpSiteImportLocalWP, OpSiteExport, OpSnapshotRestore}
	for _, op := range heavyOps {
		if got := TimeoutForOp(op); got != 10*time.Minute {
			t.Errorf("TimeoutForOp(%s) = %v, want 10m", op, got)
		}
	}
	if got := TimeoutForOp(OpDaemonStatus); got != 2*time.Minute {
		t.Errorf("TimeoutForOp(%s) = %v, want 2m", OpDaemonStatus, got)
	}
}
