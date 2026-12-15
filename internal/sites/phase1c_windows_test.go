//go:build windows

package sites

import (
	"strings"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

func TestURLEscapingAndVersionCompare(t *testing.T) {
	oldURL := "http://127.0.0.1:18000"
	if got := EscapeJSONURL(oldURL); got != `http:\/\/127.0.0.1:18000` {
		t.Fatalf("EscapeJSONURL got %q", got)
	}
	if got := EscapeURLEncoded(oldURL); got != `http%3A%2F%2F127.0.0.1%3A18000` {
		t.Fatalf("EscapeURLEncoded got %q", got)
	}

	if !IsVersionOutdated("6.8.1", "7.2") {
		t.Fatalf("expected 6.8.1 < 7.2")
	}
	if IsVersionOutdated("7.2", "7.2") {
		t.Fatalf("expected 7.2 == 7.2 not outdated")
	}
	if IsVersionOutdated("7.2.1", "7.2") {
		t.Fatalf("expected 7.2.1 > 7.2 not outdated")
	}
}

func TestLowRAMMariaDBConfigAndVSCodeLaunch(t *testing.T) {
	ini := supervisor.BuildMariaDBConfig(3307, `D:\data\db`, `D:\data\tmp`, `D:\data\err.log`, "16M")
	for _, want := range []string{
		"aria_pagecache_buffer_size = 1M",
		"key_buffer_size = 64K",
		"table_definition_cache = 64",
		"innodb_log_buffer_size = 1M",
		"innodb_buffer_pool_size = 16M",
	} {
		if !strings.Contains(ini, want) {
			t.Fatalf("my.ini missing %q:\n%s", want, ini)
		}
	}

	paths := config.NewPaths(t.TempDir())
	sp := paths.SitePathsFor("demo")
	_ = sp.EnsureDirs()
	manifest := config.SiteManifest{
		Slug: "demo",
		Mounts: []config.MountRecord{
			{Name: "my-plugin", Type: "plugin", SourceDir: `D:\code\my-plugin`, TargetPath: sp.PublicDir + `\wp-content\plugins\my-plugin`},
		},
	}
	fp, content, err := GenerateVSCodeLaunchJSON(manifest, sp)
	if err != nil {
		t.Fatalf("GenerateVSCodeLaunchJSON: %v", err)
	}
	if !strings.HasSuffix(fp, `launch.json`) || !strings.Contains(content, `"port": 9003`) || !strings.Contains(content, "D:/code/my-plugin") {
		t.Fatalf("unexpected launch.json (%s):\n%s", fp, content)
	}
}
