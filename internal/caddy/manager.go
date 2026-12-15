package caddy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
)

// TransportMode indicates whether Caddy's admin endpoint used native Windows AF_UNIX or localhost fallback.
type TransportMode string

const (
	TransportUnixSocket        TransportMode = "unix_socket"
	TransportLocalhostFallback TransportMode = "localhost_enforce_origin"
)

// SmokeTestResult captures real measured verification of Caddy start + live reload + C:-clean check.
type SmokeTestResult struct {
	OK               bool          `json:"ok"`
	Transport        TransportMode `json:"transport"`
	AdminEndpoint    string        `json:"admin_endpoint"`
	StorageRoot      string        `json:"storage_root"`
	TestPort         int           `json:"test_port"`
	InitialResponse  string        `json:"initial_response"`
	ReloadedResponse string        `json:"reloaded_response"`
	StartMs          int64         `json:"start_ms"`
	ReloadMs         int64         `json:"reload_ms"`
	StopMs           int64         `json:"stop_ms"`
	AppDataCaddyDir  bool          `json:"appdata_caddy_created"`
	FallbackReason   string        `json:"fallback_reason,omitempty"`
}

// Manager controls the portable Caddy binary with C:-clean storage and AF_UNIX admin socket.
type Manager struct {
	Paths        config.Paths
	FallbackPort int
}

// NewManager creates a Caddy Manager for paths.
func NewManager(paths config.Paths, fallbackPort int) *Manager {
	if fallbackPort <= 0 {
		fallbackPort = 20190
	}
	return &Manager{
		Paths:        paths,
		FallbackPort: fallbackPort,
	}
}

// CaddyBinary returns the path to the downloaded portable caddy.exe.
func (m *Manager) CaddyBinary() string {
	return filepath.Join(m.Paths.CaddyDir, "caddy.exe")
}

// BuildConfig builds a Caddy JSON config with file_system storage strictly inside <SLPRESS_HOME>
// and either AF_UNIX admin socket or enforce_origin localhost fallback.
func (m *Manager) BuildConfig(mode TransportMode, listenPort int, bodyText string) ([]byte, string, error) {
	var adminCfg map[string]any
	var adminEndpoint string

	if mode == TransportUnixSocket {
		// Caddy expects unix/<path> where slashes work cleanly on Windows AF_UNIX.
		sockSlash := filepath.ToSlash(m.Paths.CaddyAdminSock)
		adminEndpoint = "unix/" + sockSlash
		adminCfg = map[string]any{
			"listen": adminEndpoint,
		}
	} else {
		addr := fmt.Sprintf("127.0.0.1:%d", m.FallbackPort)
		adminEndpoint = addr
		adminCfg = map[string]any{
			"listen":         addr,
			"enforce_origin": true,
			"origins":        []string{addr, "http://" + addr},
		}
	}

	cfg := map[string]any{
		"admin": adminCfg,
		"storage": map[string]any{
			"module": "file_system",
			"root":   m.Paths.CaddyDataDir,
		},
		"logging": map[string]any{
			"logs": map[string]any{
				"default": map[string]any{
					"level": "WARN",
				},
			},
		},
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{
					"smoke": map[string]any{
						"listen": []string{fmt.Sprintf("127.0.0.1:%d", listenPort)},
						"routes": []any{
							map[string]any{
								"handle": []any{
									map[string]any{
										"handler":     "static_response",
										"status_code": 200,
										"body":        bodyText,
									},
								},
							},
						},
					},
				},
			},
		},
	}

	raw, err := json.MarshalIndent(cfg, "", "  ")
	return raw, adminEndpoint, err
}

// RunSmokeTest verifies Caddy starts, serves HTTP 200, reloads live over unix/<SLPRESS_HOME>/services/caddy/admin.sock,
// stops cleanly, and never writes to %AppData%\Caddy.
func (m *Manager) RunSmokeTest(ctx context.Context) (SmokeTestResult, error) {
	if err := m.Paths.EnsureDirs(); err != nil {
		return SmokeTestResult{}, err
	}

	appDataBefore := appDataCaddyExists()
	port, err := pickFreeLocalPort()
	if err != nil {
		return SmokeTestResult{}, fmt.Errorf("pick free test port: %w", err)
	}

	res, err := m.runSmokeWithMode(ctx, TransportUnixSocket, port)
	if err != nil {
		// Only fall back if Windows AF_UNIX genuinely fails.
		fallbackReason := err.Error()
		fbRes, fbErr := m.runSmokeWithMode(ctx, TransportLocalhostFallback, port)
		if fbErr != nil {
			return SmokeTestResult{
				OK:             false,
				Transport:      TransportUnixSocket,
				FallbackReason: fmt.Sprintf("unix socket failed (%s); localhost fallback also failed (%v)", fallbackReason, fbErr),
			}, fbErr
		}
		fbRes.FallbackReason = fallbackReason
		fbRes.AppDataCaddyDir = !appDataBefore && appDataCaddyExists()
		return fbRes, nil
	}
	res.AppDataCaddyDir = !appDataBefore && appDataCaddyExists()
	return res, nil
}

func (m *Manager) runSmokeWithMode(ctx context.Context, mode TransportMode, port int) (SmokeTestResult, error) {
	if mode == TransportUnixSocket {
		// Remove any stale socket file from a previous crash.
		_ = os.Remove(m.Paths.CaddyAdminSock)
		if len(m.Paths.CaddyAdminSock) >= 104 {
			return SmokeTestResult{}, fmt.Errorf("AF_UNIX socket path length %d exceeds Windows 108-byte sun_path limit: %s", len(m.Paths.CaddyAdminSock), m.Paths.CaddyAdminSock)
		}
	}

	cfg1, endpoint, err := m.BuildConfig(mode, port, "sleeklocal-smoke-v1")
	if err != nil {
		return SmokeTestResult{}, err
	}
	if err := os.WriteFile(m.Paths.CaddyConfigFile, cfg1, 0o600); err != nil {
		return SmokeTestResult{}, err
	}

	cmd := exec.CommandContext(ctx, m.CaddyBinary(), "run", "--config", m.Paths.CaddyConfigFile)
	cmd.Env = mergeEnv(os.Environ(), m.Paths.CaddyEnv())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	startT := time.Now()
	if err := cmd.Start(); err != nil {
		return SmokeTestResult{}, fmt.Errorf("start caddy.exe: %w", err)
	}

	// Exactly ONE goroutine owns cmd.Wait() so it is never called twice.
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	exited := false
	cleanup := func() {
		if !exited && cmd.Process != nil {
			_ = cmd.Process.Kill()
			<-waitDone
			exited = true
		}
		if mode == TransportUnixSocket {
			_ = os.Remove(m.Paths.CaddyAdminSock)
		}
	}
	defer cleanup()

	adminClient := m.adminHTTPClient(mode)
	httpClient := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
	testURL := fmt.Sprintf("http://127.0.0.1:%d/", port)

	// Wait up to 5s for Caddy admin + HTTP listener to come online.
	var body1 string
	ready := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, err := fetchBody(httpClient, testURL)
		if err == nil && strings.TrimSpace(b) == "sleeklocal-smoke-v1" {
			body1 = strings.TrimSpace(b)
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	startMs := time.Since(startT).Milliseconds()
	if !ready {
		return SmokeTestResult{}, fmt.Errorf("caddy did not become ready on %s (%s): %s", endpoint, testURL, strings.TrimSpace(stderr.String()))
	}

	// Verify live zero-downtime reload over the admin endpoint (POST /load).
	cfg2, _, err := m.BuildConfig(mode, port, "sleeklocal-smoke-v2-reloaded")
	if err != nil {
		return SmokeTestResult{}, err
	}
	if err := os.WriteFile(m.Paths.CaddyConfigFile, cfg2, 0o600); err != nil {
		return SmokeTestResult{}, err
	}

	reloadT := time.Now()
	if err := m.adminPost(adminClient, mode, "/load", "application/json", cfg2); err != nil {
		return SmokeTestResult{}, fmt.Errorf("admin reload over %s failed: %w (stderr: %s)", endpoint, err, strings.TrimSpace(stderr.String()))
	}

	var body2 string
	reloaded := false
	reloadDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(reloadDeadline) {
		b, err := fetchBody(httpClient, testURL)
		if err == nil && strings.TrimSpace(b) == "sleeklocal-smoke-v2-reloaded" {
			body2 = strings.TrimSpace(b)
			reloaded = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	reloadMs := time.Since(reloadT).Milliseconds()
	if !reloaded {
		return SmokeTestResult{}, fmt.Errorf("caddy did not serve reloaded config over %s", endpoint)
	}

	// Graceful stop via POST /stop over the admin endpoint.
	httpClient.CloseIdleConnections()
	stopT := time.Now()
	if stopErr := m.adminPost(adminClient, mode, "/stop", "", nil); stopErr != nil {
		// Fall back immediately to clean termination if /stop is rejected.
		cleanup()
	}
	adminClient.CloseIdleConnections()
	if !exited {
		select {
		case <-waitDone:
			exited = true
		case <-time.After(5 * time.Second):
			cleanup()
		}
	}
	stopMs := time.Since(stopT).Milliseconds()
	if mode == TransportUnixSocket {
		_ = os.Remove(m.Paths.CaddyAdminSock)
	}

	return SmokeTestResult{
		OK:               true,
		Transport:        mode,
		AdminEndpoint:    endpoint,
		StorageRoot:      m.Paths.CaddyDataDir,
		TestPort:         port,
		InitialResponse:  body1,
		ReloadedResponse: body2,
		StartMs:          startMs,
		ReloadMs:         reloadMs,
		StopMs:           stopMs,
	}, nil
}

func (m *Manager) adminHTTPClient(mode TransportMode) *http.Client {
	if mode == TransportUnixSocket {
		sockPath := m.Paths.CaddyAdminSock
		return &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, "unix", sockPath)
				},
			},
		}
	}
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
}

func (m *Manager) adminPost(client *http.Client, mode TransportMode, path, contentType string, body []byte) error {
	var url string
	var origin string
	if mode == TransportUnixSocket {
		url = "http://unix" + path
	} else {
		addr := fmt.Sprintf("127.0.0.1:%d", m.FallbackPort)
		url = "http://" + addr + path
		origin = "http://" + addr
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func fetchBody(client *http.Client, url string) (string, error) {
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return string(b), err
}

func pickFreeLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func mergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		skip := false
		for okKey := range overrides {
			if strings.EqualFold(k, okKey) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func appDataCaddyExists() bool {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(appData, "Caddy"))
	return err == nil
}
