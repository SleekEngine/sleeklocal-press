package mcp

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ServeStdio runs the MCP JSON-RPC 2.0 protocol over newline-delimited stdin/stdout.
// Zero TCP ports are opened; stdout is strictly reserved for JSON-RPC frames.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)

	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if _, err := out.Write(append(b, '\n')); err != nil {
			return err
		}
		return nil
	}

	notify := func(n jsonRPCNotification) {
		_ = writeJSON(n)
	}

	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		resp := s.HandleRaw(serveCtx, []byte(line), notify)
		if resp != nil {
			if err := writeJSON(resp); err != nil {
				return err
			}
		}
	}
	cancel()
	s.Wait()
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// HTTPServerInfo describes a running hardened loopback MCP HTTP server.
type HTTPServerInfo struct {
	Addr        string `json:"addr"`
	Endpoint    string `json:"endpoint"`
	BearerToken string `json:"bearer_token"`
}

// StartHTTP starts the optional hardened loopback MCP HTTP server (`--http 127.0.0.1:<port>`).
// Enforces:
// 1. Strict loopback bind address only (127.0.0.1 / localhost / ::1)
// 2. Per-session random 256-bit Authorization: Bearer <token> (constant-time compare)
// 3. Strict Host header check (blocks DNS rebinding)
// 4. Strict Origin header check (blocks cross-origin browser requests)
func (s *Server) StartHTTP(bindAddr string) (*http.Server, HTTPServerInfo, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(bindAddr))
	if err != nil {
		return nil, HTTPServerInfo{}, fmt.Errorf("invalid --http address %q (expected 127.0.0.1:<port>): %w", bindAddr, err)
	}
	lowerHost := strings.ToLower(strings.TrimSpace(host))
	if lowerHost != "127.0.0.1" && lowerHost != "localhost" && lowerHost != "::1" {
		return nil, HTTPServerInfo{}, fmt.Errorf("refusing non-loopback --http bind host %q (only 127.0.0.1/localhost allowed)", host)
	}

	tokBuf := make([]byte, 32)
	if _, err := rand.Read(tokBuf); err != nil {
		return nil, HTTPServerInfo{}, fmt.Errorf("generate MCP HTTP bearer token: %w", err)
	}
	token := hex.EncodeToString(tokBuf)

	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", portStr))
	if err != nil {
		return nil, HTTPServerInfo{}, fmt.Errorf("listen on %s: %w", bindAddr, err)
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	actualAddr := fmt.Sprintf("127.0.0.1:%d", actualPort)

	allowedHosts := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", actualPort): true,
		fmt.Sprintf("localhost:%d", actualPort): true,
		fmt.Sprintf("[::1]:%d", actualPort):     true,
	}

	handler := s.newHardenedHTTPHandler(token, allowedHosts)
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		_ = httpSrv.Serve(ln)
	}()

	info := HTTPServerInfo{
		Addr:        actualAddr,
		Endpoint:    fmt.Sprintf("http://%s/mcp", actualAddr),
		BearerToken: token,
	}
	return httpSrv, info, nil
}

func (s *Server) newHardenedHTTPHandler(bearerToken string, allowedHosts map[string]bool) http.Handler {
	expectedAuth := "Bearer " + bearerToken
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Strict Host validation (prevents DNS rebinding attacks).
		reqHost := strings.ToLower(strings.TrimSpace(r.Host))
		if !allowedHosts[reqHost] {
			http.Error(w, "Forbidden: invalid Host header", http.StatusForbidden)
			return
		}

		// 2. Strict Origin validation (blocks cross-origin browser requests).
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !allowedHosts[strings.ToLower(u.Host)] {
				http.Error(w, "Forbidden: disallowed Origin header", http.StatusForbidden)
				return
			}
		}

		// 3. Per-session random Bearer token check (constant-time).
		auth := r.Header.Get("Authorization")
		if subtle.ConstantTimeCompare([]byte(auth), []byte(expectedAuth)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sleeklocal-press-mcp"`)
			http.Error(w, "Unauthorized: valid Authorization: Bearer token required", http.StatusUnauthorized)
			return
		}

		if r.URL.Path != "/mcp" && r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
		if err != nil {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		resp := s.HandleRaw(r.Context(), body, nil)
		if resp == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
}
