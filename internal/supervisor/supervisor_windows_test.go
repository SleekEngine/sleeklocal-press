//go:build windows

package supervisor

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDPAPISecretsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	secPath := filepath.Join(dir, "secrets.dpapi")

	sec1, err := LoadOrCreateSecrets(secPath)
	if err != nil {
		t.Fatalf("LoadOrCreateSecrets create: %v", err)
	}
	if len(sec1.MariaDBRootPassword) < 32 {
		t.Fatalf("expected strong random password, got len=%d", len(sec1.MariaDBRootPassword))
	}

	raw, err := os.ReadFile(secPath)
	if err != nil {
		t.Fatalf("read secrets.dpapi: %v", err)
	}
	if bytes.Contains(raw, []byte(sec1.MariaDBRootPassword)) {
		t.Fatalf("secrets.dpapi MUST NOT contain plaintext password")
	}

	sec2, err := LoadOrCreateSecrets(secPath)
	if err != nil {
		t.Fatalf("LoadOrCreateSecrets reload: %v", err)
	}
	if sec1.MariaDBRootPassword != sec2.MariaDBRootPassword {
		t.Fatalf("reloaded password mismatch")
	}
}

func TestJobObjectKillsChildOnClose(t *testing.T) {
	job, err := NewJob()
	if err != nil {
		t.Fatalf("NewJob: %v", err)
	}

	// Spawn a harmless long-running built-in command suspended -> assigned -> resumed inside the Job Object.
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	pingExe := filepath.Join(winDir, "System32", "PING.EXE")
	proc, err := job.StartProcess(ProcessSpec{
		ExePath: pingExe,
		Args:    []string{"-n", "30", "127.0.0.1"},
	})
	if err != nil {
		_ = job.Close()
		t.Fatalf("StartProcess: %v", err)
	}
	if !proc.Running() || proc.PID() == 0 {
		_ = job.Close()
		t.Fatalf("expected running child process, got pid=%d running=%v", proc.PID(), proc.Running())
	}

	// Closing the Job Object MUST immediately terminate the child process.
	if err := job.Close(); err != nil {
		t.Fatalf("job.Close: %v", err)
	}

	select {
	case <-proc.WaitCh():
	case <-time.After(3 * time.Second):
		_ = proc.Terminate()
		t.Fatalf("child process was NOT killed when Job Object closed")
	}
}

func TestBuildMariaDBConfig(t *testing.T) {
	cfg := BuildMariaDBConfig(3307, `D:\data\services\mariadb-11.4-data`, `D:\data\tmp\mariadb`, `D:\data\logs\mariadb.log`, "32M")
	for _, want := range []string{
		"port = 3307",
		"bind-address = 127.0.0.1",
		"skip-name-resolve",
		"performance_schema = OFF",
		"tmpdir = D:/data/tmp/mariadb",
		"innodb_buffer_pool_size = 32M",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("my.ini missing %q:\n%s", want, cfg)
		}
	}
}
