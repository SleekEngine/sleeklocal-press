package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

type mockCaller struct {
	handler func(op string, params any) (any, error)
}

func (m mockCaller) Call(_ context.Context, op string, params any, out any) error {
	res, err := m.handler(op, params)
	if err != nil {
		return err
	}
	if out != nil && res != nil {
		b, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, out)
	}
	return nil
}

func TestMCPStdioInitializeListToolsAsyncAndProtectedError(t *testing.T) {
	caller := mockCaller{
		handler: func(op string, params any) (any, error) {
			switch op {
			case ipc.OpSiteList:
				return []ipc.SiteSummary{{Slug: "demo", URL: "http://127.0.0.1:18000", Status: "running"}}, nil
			case ipc.OpSiteCreate:
				p, ok := params.(ipc.SiteCreateParams)
				if !ok || !p.HTTPS || p.PortOnly {
					t.Fatalf("expected bare site_create to default to HTTPS=true PortOnly=false, got %+v", params)
				}
				return ipc.JobInfo{JobID: "job_test_1", Kind: "site_create", SiteSlug: "demo2", Status: "running", Stage: "provisioning_site", Progress: 5}, nil
			case ipc.OpSiteDelete:
				return nil, ipc.NewError(ipc.CodeProtectedSiteBlocked, "Site is protected", "Unlock interactively.", false)
			default:
				return nil, ipc.NewError(ipc.CodeInvalidArgument, "unexpected op "+op, "", false)
			}
		},
	}

	srv := NewServer("0.2.0-test", caller)

	inputLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"site_create","arguments":{"slug":"demo2"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"site_delete","arguments":{"slug":"demo"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(inputLines), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSON-RPC responses (no response for notification), got %d:\n%s", len(lines), out.String())
	}

	// 1. Verify initialize includes instructions.
	if !strings.Contains(lines[0], "site_request") || !strings.Contains(lines[0], "PROTECTED_SITE_BLOCKED") {
		t.Fatalf("initialize missing expected instructions: %s", lines[0])
	}

	// 2. Verify tools/list exposes all 32 tools and NEVER exposes protect_off.
	if strings.Contains(lines[1], "protect_off") {
		t.Fatalf("MCP must NEVER expose protect_off tool")
	}
	for _, mustHave := range []string{"site_list", "site_request", "db_query_readonly", "mail_list", "job_status", "site_switch_runtime"} {
		if !strings.Contains(lines[1], `"`+mustHave+`"`) {
			t.Fatalf("tools/list missing %s", mustHave)
		}
	}

	// 3. Verify site_create returns async job_id immediately.
	if !strings.Contains(lines[2], "job_test_1") || !strings.Contains(lines[2], `\"status\":\"running\"`) {
		t.Fatalf("site_create did not return async job envelope: %s", lines[2])
	}

	// 4. Verify protected site_delete returns isError=true with PROTECTED_SITE_BLOCKED.
	if !strings.Contains(lines[3], `"isError":true`) || !strings.Contains(lines[3], "PROTECTED_SITE_BLOCKED") {
		t.Fatalf("protected site_delete did not return canonical error: %s", lines[3])
	}
}

func TestMCPHTTPHardeningBearerHostOrigin(t *testing.T) {
	caller := mockCaller{
		handler: func(op string, _ any) (any, error) {
			return []ipc.SiteSummary{}, nil
		},
	}
	srv := NewServer("0.2.0-test", caller)

	// Non-loopback host must be refused.
	if _, _, err := srv.StartHTTP("0.0.0.0:18990"); err == nil {
		t.Fatalf("expected non-loopback --http bind to fail")
	}

	httpSrv, info, err := srv.StartHTTP("127.0.0.1:0")
	if err != nil {
		t.Fatalf("StartHTTP failed: %v", err)
	}
	defer httpSrv.Close()

	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	// 1. Missing Bearer token -> 401.
	resp, err := http.Post(info.Endpoint, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST without auth failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Bearer token, got %d", resp.StatusCode)
	}

	// 2. Bad Origin header -> 403.
	req, _ := http.NewRequest(http.MethodPost, info.Endpoint, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+info.BearerToken)
	req.Header.Set("Origin", "https://evil.example.com")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST bad origin failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on evil Origin, got %d", resp.StatusCode)
	}

	// 3. DNS rebinding Host header -> 403.
	req, _ = http.NewRequest(http.MethodPost, info.Endpoint, strings.NewReader(body))
	req.Host = "evil.rebind.test:9999"
	req.Header.Set("Authorization", "Bearer "+info.BearerToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST evil host failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on mismatched Host header, got %d", resp.StatusCode)
	}

	// 4. Valid Host + Bearer -> 200.
	req, _ = http.NewRequest(http.MethodPost, info.Endpoint, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+info.BearerToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("valid POST failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid Bearer + Host, got %d", resp.StatusCode)
	}
}

func TestMCPPhase2BToolsWiredZeroPlaceholders(t *testing.T) {
	if got := len(AllTools()); got != 32 {
		t.Fatalf("expected 32 MCP tools, got %d", got)
	}

	var sawBlueprintSanitize bool
	var sawShareConfirmFalse bool
	caller := mockCaller{
		handler: func(op string, params any) (any, error) {
			switch op {
			case ipc.OpSiteExport:
				return ipc.JobInfo{JobID: "job_exp", Kind: "site_export", Status: "running", Stage: "exporting_site"}, nil
			case ipc.OpSiteImportLocalWP:
				return ipc.JobInfo{JobID: "job_lwp", Kind: "site_import_localwp", Status: "running", Stage: "importing_localwp"}, nil
			case ipc.OpBlueprintList:
				return ipc.BlueprintListResult{Count: 1, Blueprints: []ipc.BlueprintSummary{{Name: "starter", Sanitized: true}}}, nil
			case ipc.OpBlueprintSave:
				if bp, ok := params.(ipc.BlueprintSaveParams); ok && bp.Sanitize {
					sawBlueprintSanitize = true
				}
				return ipc.JobInfo{JobID: "job_bp", Kind: "blueprint_save", Status: "running", Stage: "saving_blueprint"}, nil
			case ipc.OpBlueprintDelete:
				return ipc.BlueprintDeleteResult{Name: "starter", Deleted: true}, nil
			case ipc.OpSiteShare:
				if sp, ok := params.(ipc.SiteShareParams); ok && !sp.ConfirmCustomerData {
					sawShareConfirmFalse = true
				}
				return ipc.SiteShareResult{Slug: "demo", Action: "start", Active: true, PublicURL: "https://demo.trycloudflare.com", AuthEnabled: true}, nil
			default:
				return nil, ipc.NewError(ipc.CodeInvalidArgument, "unexpected op "+op, "", false)
			}
		},
	}

	srv := NewServer("0.2.0-m2b", caller)
	inputLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"site_export","arguments":{"slug":"demo"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"site_import_localwp","arguments":{"folder":"D:\\fake-local"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"blueprint_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"blueprint_save","arguments":{"slug":"demo","name":"starter"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"blueprint_delete","arguments":{"name":"starter"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"site_preview_tunnel","arguments":{"slug":"demo","action":"start"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(inputLines), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}
	text := out.String()
	for _, want := range []string{"job_exp", "job_lwp", "starter", "job_bp", "trycloudflare.com"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in MCP responses:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"isError":true`) {
		t.Fatalf("unexpected MCP error in tool calls:\n%s", text)
	}
	if !sawBlueprintSanitize {
		t.Fatalf("blueprint_save must default sanitize=true when omitted")
	}
	if !sawShareConfirmFalse {
		t.Fatalf("site_preview_tunnel must never bypass customer-data human confirmation")
	}
}

func TestMCPSiteDevTogglesPHPControlsAndBoundary(t *testing.T) {
	// Ensure exact 32-tool count is preserved and UAC/trust_ca is never exposed over MCP.
	tools := AllTools()
	if len(tools) != 32 {
		t.Fatalf("expected 32 MCP tools, got %d", len(tools))
	}
	for _, tl := range tools {
		if strings.Contains(tl.Name, "trust_ca") || strings.Contains(tl.Name, "protect_off") {
			t.Fatalf("forbidden UAC/unlock tool exposed over MCP: %s", tl.Name)
		}
	}

	var gotParams ipc.SiteConfigParams
	caller := mockCaller{
		handler: func(op string, params any) (any, error) {
			if op != ipc.OpSiteConfig {
				return nil, ipc.NewError(ipc.CodeInvalidArgument, "unexpected op "+op, "", false)
			}
			p, ok := params.(ipc.SiteConfigParams)
			if !ok {
				t.Fatalf("expected SiteConfigParams, got %T", params)
			}
			gotParams = p
			return ipc.SiteConfigResult{
				Slug:         p.Slug,
				PostMaxSize:  "512M",
				MaxInputVars: 5000,
				PHPRestarted: true,
			}, nil
		},
	}

	srv := NewServer("0.1.0", caller)
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"site_dev_toggles","arguments":{"slug":"demo","post_max_size":"512M","max_input_vars":5000,"reload_php":true}}}` + "\n"
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(req), &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	if strings.Contains(out.String(), `"isError":true`) {
		t.Fatalf("unexpected MCP error: %s", out.String())
	}
	if gotParams.PostMaxSize == nil || *gotParams.PostMaxSize != "512M" {
		t.Fatalf("expected post_max_size=512M forwarded, got %+v", gotParams)
	}
	if gotParams.MaxInputVars == nil || *gotParams.MaxInputVars != 5000 {
		t.Fatalf("expected max_input_vars=5000 forwarded, got %+v", gotParams)
	}
	if !gotParams.ReloadPHP {
		t.Fatalf("expected reload_php=true forwarded, got %+v", gotParams)
	}
}
