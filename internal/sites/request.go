//go:build windows

package sites

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

const (
	// SiteRequestMaxBodyBytes caps returned response bodies at 8 KB.
	SiteRequestMaxBodyBytes = 8 * 1024
	// siteRequestMaxDrainBytes drains extra bytes cleanly so Caddy never logs wsasend resets.
	siteRequestMaxDrainBytes = 512 * 1024
)

// ExecuteSiteRequest sends an HTTP request (guest or authenticated as_admin via 1-time HMAC token)
// to a running local site and returns status, key headers, latency ms, 8 KB capped body,
// and ONLY the new debug.log & php-error.log lines emitted during that request.
func ExecuteSiteRequest(
	ctx context.Context,
	manifest config.SiteManifest,
	sp config.SitePaths,
	params ipc.SiteRequestParams,
) (ipc.SiteRequestResult, error) {
	method := strings.ToUpper(strings.TrimSpace(params.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
	default:
		return ipc.SiteRequestResult{}, ipc.NewError(
			ipc.CodeInvalidArgument,
			fmt.Sprintf("Unsupported HTTP method %q.", method),
			"Use GET, HEAD, POST, PUT, PATCH, DELETE, or OPTIONS.",
			false,
		)
	}

	if manifest.Protected && params.AsAdmin {
		return ipc.SiteRequestResult{}, ipc.NewError(
			ipc.CodeProtectedSiteBlocked,
			fmt.Sprintf("Site %q is protected; authenticated as_admin requests via site_request are refused.", manifest.Slug),
			fmt.Sprintf("Omit `as_admin` to inspect as a guest, or unlock manually with `slpress protect %s off`.", manifest.Slug),
			false,
		)
	}
	if manifest.Protected && method != http.MethodGet && method != http.MethodHead {
		return ipc.SiteRequestResult{}, ipc.NewError(
			ipc.CodeProtectedSiteBlocked,
			fmt.Sprintf("Site %q is protected; %s requests via site_request are refused (GET/HEAD only).", manifest.Slug, method),
			fmt.Sprintf("Unlock manually with `slpress protect %s off` in an interactive terminal before sending mutating requests.", manifest.Slug),
			false,
		)
	}

	reqPath := strings.TrimSpace(params.Path)
	if reqPath == "" {
		reqPath = "/"
	}
	if !strings.HasPrefix(reqPath, "/") {
		reqPath = "/" + reqPath
	}

	baseURL := manifest.URL()
	targetURL := strings.TrimRight(baseURL, "/") + reqPath

	jar, err := cookiejar.New(nil)
	if err != nil {
		return ipc.SiteRequestResult{}, err
	}

	dialPort := manifest.Port
	if manifest.HTTPSEnabled && manifest.Domain != "" {
		if manifest.HTTPSPort > 0 {
			dialPort = manifest.HTTPSPort
		} else {
			dialPort = 443
		}
	}

	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(dctx, "tcp", fmt.Sprintf("127.0.0.1:%d", dialPort))
		},
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Jar:       jar,
		Timeout:   30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}

	// Optional as_admin authentication using internal single-use HMAC token against sleek-autologin.php.
	if params.AsAdmin {
		tok, tokErr := CreateOneTimeLoginToken(sp, manifest.AdminUser, 60*time.Second)
		if tokErr != nil {
			return ipc.SiteRequestResult{}, fmt.Errorf("create admin session token: %w", tokErr)
		}
		loginURL := strings.TrimRight(baseURL, "/") + "/?sleek_autologin=" + url.QueryEscape(tok)
		loginReq, err := http.NewRequestWithContext(ctx, http.MethodGet, loginURL, nil)
		if err != nil {
			return ipc.SiteRequestResult{}, err
		}
		// Do not follow the 302 redirect to /wp-admin/ during the handshake — we only need the Set-Cookie headers!
		noRedirClient := &http.Client{
			Transport: tr,
			Jar:       jar,
			Timeout:   20 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		loginResp, err := noRedirClient.Do(loginReq)
		if err != nil {
			return ipc.SiteRequestResult{}, fmt.Errorf("admin auth handshake failed: %w", err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(loginResp.Body, 64*1024))
		_ = loginResp.Body.Close()
		if loginResp.StatusCode >= 400 {
			return ipc.SiteRequestResult{}, ipc.NewError(
				ipc.CodeInternalError,
				fmt.Sprintf("as_admin login handshake returned HTTP %d.", loginResp.StatusCode),
				"Verify sleek-autologin.php is intact and the site has an administrator account.",
				false,
			)
		}
	}

	// Capture log file byte offsets strictly BEFORE executing the target request.
	debugLogPath := filepath.Join(sp.PublicDir, "wp-content", "debug.log")
	phpLogPath := sp.PHPErrorLog
	debugOffsetBefore := fileSizeOrZero(debugLogPath)
	phpOffsetBefore := fileSizeOrZero(phpLogPath)

	var bodyReader io.Reader
	if params.Body != "" {
		bodyReader = strings.NewReader(params.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return ipc.SiteRequestResult{}, ipc.NewError(ipc.CodeInvalidArgument, fmt.Sprintf("Invalid request URL/method: %v", err), "Provide a valid path starting with '/'.", false)
	}
	for k, v := range params.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	if params.Body != "" && req.Header.Get("Content-Type") == "" {
		if strings.HasPrefix(strings.TrimSpace(params.Body), "{") || strings.HasPrefix(strings.TrimSpace(params.Body), "[") {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}

	startT := time.Now()
	resp, err := client.Do(req)
	latMs := time.Since(startT).Milliseconds()
	if err != nil {
		return ipc.SiteRequestResult{}, ipc.NewError(
			ipc.CodeInternalError,
			fmt.Sprintf("HTTP request %s %s failed: %v", method, targetURL, err),
			fmt.Sprintf("Verify site %q is running via `slpress status %s`.", manifest.Slug, manifest.Slug),
			true,
		)
	}

	limited, readErr := io.ReadAll(io.LimitReader(resp.Body, SiteRequestMaxBodyBytes+1))
	// Drain remainder cleanly to avoid Caddy wsasend connection-reset noise.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, siteRequestMaxDrainBytes))
	_ = resp.Body.Close()
	if readErr != nil {
		return ipc.SiteRequestResult{}, fmt.Errorf("read response body: %w", readErr)
	}

	bodyTruncated := false
	if len(limited) > SiteRequestMaxBodyBytes {
		limited = limited[:SiteRequestMaxBodyBytes]
		bodyTruncated = true
	}

	// Extract ONLY newly appended debug.log and php-error.log lines produced by this request.
	newDebugLines := readNewLogLines(debugLogPath, debugOffsetBefore)
	newPHPLines := readNewLogLines(phpLogPath, phpOffsetBefore)

	redacted := false
	if !manifest.AllowAISecrets {
		for i, ln := range newDebugLines {
			if r, ch := RedactLogContent(ln); ch {
				newDebugLines[i] = r
				redacted = true
			}
		}
		for i, ln := range newPHPLines {
			if r, ch := RedactLogContent(ln); ch {
				newPHPLines[i] = r
				redacted = true
			}
		}
	}

	keyHeaders := make(map[string]string)
	for _, h := range []string{"Content-Type", "Location", "Cache-Control", "X-Redirect-By", "X-WP-Total", "X-WP-TotalPages", "Link"} {
		if v := resp.Header.Get(h); v != "" {
			keyHeaders[h] = v
		}
	}
	if cookies := resp.Cookies(); len(cookies) > 0 {
		names := make([]string, 0, len(cookies))
		for _, c := range cookies {
			names = append(names, c.Name)
		}
		keyHeaders["Set-Cookie-Names"] = strings.Join(names, ", ")
	}

	res := ipc.SiteRequestResult{
		Slug:             manifest.Slug,
		Method:           method,
		URL:              resp.Request.URL.String(),
		AsAdmin:          params.AsAdmin,
		StatusCode:       resp.StatusCode,
		Status:           resp.Status,
		Headers:          keyHeaders,
		LatencyMs:        latMs,
		Body:             string(limited),
		BodyBytes:        len(limited),
		BodyTruncated:    bodyTruncated,
		NewDebugLogLines: newDebugLines,
		NewPHPErrorLines: newPHPLines,
		Redacted:         redacted,
	}
	if redacted {
		res.RedactionHint = RedactionHintText
	}
	return res, nil
}

func fileSizeOrZero(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func readNewLogLines(path string, offset int64) []string {
	f, err := os.Open(path)
	if err != nil {
		return []string{}
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return []string{}
	}
	size := fi.Size()
	if size <= offset {
		// Handle log rotation/truncation during request gracefully.
		if size > 0 && size < offset {
			offset = 0
		} else {
			return []string{}
		}
	}

	toRead := size - offset
	const maxDelta = 64 * 1024
	if toRead > maxDelta {
		offset = size - maxDelta
		toRead = maxDelta
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return []string{}
	}
	buf := make([]byte, toRead)
	n, _ := io.ReadFull(f, buf)
	if n <= 0 {
		return []string{}
	}
	norm := strings.ReplaceAll(string(buf[:n]), "\r\n", "\n")
	rawLines := strings.Split(norm, "\n")
	out := make([]string, 0, len(rawLines))
	for _, ln := range rawLines {
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	return out
}
