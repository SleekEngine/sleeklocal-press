//go:build windows

package caddy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
)

func TestBuildServiceConfigHardeningC2AndM1(t *testing.T) {
	paths := config.NewPaths(t.TempDir())
	mgr := NewManager(paths, 2020)

	raw, _, err := mgr.BuildSitesConfig(
		TransportUnixSocket,
		[]SiteRoute{
			{
				Slug:             "shop",
				Port:             18000,
				Domain:           "shop.test",
				PublicDir:        `D:\data\sites\shop\public`,
				FastCGIUpstreams: []string{"127.0.0.1:19000"},
			},
		},
		[]AdminerRoute{
			{
				Slug:             "shop",
				Port:             18900,
				WrapperDir:       `D:\data\services\adminer\shop`,
				FastCGIUpstreams: []string{"127.0.0.1:19000"},
			},
		},
		PreviewRoute{
			Slug:             "shop",
			Port:             19500,
			PublicDir:        `D:\data\sites\shop\public`,
			FastCGIUpstreams: []string{"127.0.0.1:19000"},
			BasicAuthUser:    "preview",
			BasicAuthHash:    "$2a$10$dummy",
		},
	)
	if err != nil {
		t.Fatalf("BuildServiceConfig: %v", err)
	}

	var parsed struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct {
					Routes []map[string]any `json:"routes"`
				} `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal caddy json: %v", err)
	}

	// 1. Site listener MUST have a strict Host matcher (127.0.0.1, localhost, shop.test) + 403 fallback.
	siteSrv, ok := parsed.Apps.HTTP.Servers["site_shop"]
	if !ok {
		t.Fatalf("missing site_shop server")
	}
	if len(siteSrv.Routes) < 2 {
		t.Fatalf("expected host-matched route + 403 fallback on site_shop, got %d routes", len(siteSrv.Routes))
	}
	siteRouteJSON, _ := json.Marshal(siteSrv.Routes[0]["match"])
	for _, wantHost := range []string{"127.0.0.1", "localhost", "shop.test"} {
		if !strings.Contains(string(siteRouteJSON), `"`+wantHost+`"`) {
			t.Fatalf("site_shop host matcher missing %q: %s", wantHost, string(siteRouteJSON))
		}
	}
	fallbackJSON, _ := json.Marshal(siteSrv.Routes[1])
	if !strings.Contains(string(fallbackJSON), `"status_code":403`) {
		t.Fatalf("site_shop missing 403 host fallback: %s", string(fallbackJSON))
	}

	// 2. Preview listener MUST NOT have a top-level host matcher (must accept *.trycloudflare.com).
	prevSrv, ok := parsed.Apps.HTTP.Servers["preview_shop"]
	if !ok {
		t.Fatalf("missing preview_shop server")
	}
	if _, hasMatch := prevSrv.Routes[0]["match"]; hasMatch {
		t.Fatalf("preview_shop must NOT restrict Host header (breaks *.trycloudflare.com): %+v", prevSrv.Routes[0]["match"])
	}

	// 3. Both site and preview subroutes MUST deny sensitive paths BEFORE file_server.
	for _, name := range []string{"site_shop", "preview_shop"} {
		srv := parsed.Apps.HTTP.Servers[name]
		subJSONBytes, _ := json.Marshal(srv.Routes[0])
		subJSON := string(subJSONBytes)
		denyIdx := strings.Index(subJSON, `"/wp-content/database/*"`)
		fsIdx := strings.Index(subJSON, `"handler":"file_server"`)
		if denyIdx < 0 || fsIdx < 0 || denyIdx > fsIdx {
			t.Fatalf("%s: expected sensitive deny route before file_server (denyIdx=%d fsIdx=%d)", name, denyIdx, fsIdx)
		}
		for _, pat := range []string{`"/.*"`, `"*/.*"`, `"*/debug.log*"`, `"*.sql"`, `"*.bak"`, `"/wp-config*"`} {
			if !strings.Contains(subJSON, pat) {
				t.Fatalf("%s missing deny pattern %s", name, pat)
			}
		}
	}

	// 4. Preview listener file_server MUST be gated by safe static extension allowlist + 403 catch-all.
	prevBytes, _ := json.Marshal(prevSrv.Routes[0])
	prevStr := string(prevBytes)
	if !strings.Contains(prevStr, `"*.css"`) || !strings.Contains(prevStr, `"*.woff2"`) || !strings.Contains(prevStr, `file type not allowed`) {
		t.Fatalf("preview_shop missing extension allowlist or 403 catch-all")
	}
}
