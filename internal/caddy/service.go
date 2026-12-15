//go:build windows

package caddy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
	"github.com/SleekEngine/sleeklocal-press/internal/supervisor"
)

// SiteRoute defines one active site served by Caddy over FastCGI.
type SiteRoute struct {
	Slug             string
	Port             int
	Domain           string
	HTTPSEnabled     bool
	HTTPSPort        int
	PublicDir        string
	FastCGIUpstreams []string
	FastCGIEnv       map[string]string
}

// AdminerRoute defines an ephemeral localhost-only Adminer route served strictly outside site public/.
type AdminerRoute struct {
	Slug             string
	Port             int
	WrapperDir       string
	FastCGIUpstreams []string
	FastCGIEnv       map[string]string
}

// PreviewRoute defines a dedicated hardened Caddy preview listener for `slpress share` / cloudflared:
// - Optional HTTP Basic Auth (ON by default with random credentials)
// - xmlrpc.php blocked (403)
// - Auto-login routes blocked (403) and SLEEK_LOCAL_ONLY omitted (defense in depth)
// - Adminer is NEVER mounted on preview listeners
// - Host-gated SLEEK_PREVIEW_ACTIVE=1 + SLEEK_HOST_KEY + SLEEK_PREVIEW_STATE_FILE
type PreviewRoute struct {
	Slug             string
	Port             int
	PublicDir        string
	FastCGIUpstreams []string
	FastCGIEnv       map[string]string
	BasicAuthUser    string
	BasicAuthHash    string
}

// Service owns the long-running Caddy process inside slpressd's Windows Job Object,
// routing all active sites and reloading live over the AF_UNIX admin socket.
type Service struct {
	mu       sync.Mutex
	mgr      *Manager
	job      *supervisor.Job
	mode     TransportMode
	endpoint string
	proc     *supervisor.ManagedProcess
	logFile  *os.File
	routes   map[string]SiteRoute
	adminers map[string]AdminerRoute
	previews map[string]PreviewRoute
	lastErr  string
}

// NewService constructs a persistent Caddy Service managed by slpressd.
func NewService(paths config.Paths, fallbackPort int, job *supervisor.Job) *Service {
	return &Service{
		mgr:      NewManager(paths, fallbackPort),
		job:      job,
		routes:   make(map[string]SiteRoute),
		adminers: make(map[string]AdminerRoute),
		previews: make(map[string]PreviewRoute),
	}
}

// BuildSitesConfig constructs Caddy v2 JSON config for all active sites, ephemeral Adminer routes,
// and isolated preview tunnel listeners.
func (m *Manager) BuildSitesConfig(mode TransportMode, routes []SiteRoute, adminers []AdminerRoute, previews ...PreviewRoute) ([]byte, string, error) {
	var adminCfg map[string]any
	var adminEndpoint string

	if mode == TransportUnixSocket {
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

	sorted := append([]SiteRoute(nil), routes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Slug < sorted[j].Slug })

	servers := make(map[string]any, len(sorted)+len(adminers)+len(previews)+2)
	httpsByPort := make(map[int][]any)
	httpsSubjects := make([]string, 0)

	for _, r := range sorted {
		subroutes := buildWordPressSubroutes(r)
		allowedHosts := buildAllowedSiteHosts(r)
		servers["site_"+r.Slug] = map[string]any{
			"listen": []string{fmt.Sprintf("127.0.0.1:%d", r.Port)},
			"automatic_https": map[string]any{
				"disable": true,
			},
			"routes": []any{
				map[string]any{
					"match": []any{
						map[string]any{
							"host": allowedHosts,
						},
					},
					"handle": []any{
						map[string]any{
							"handler": "subroute",
							"routes":  subroutes,
						},
					},
					"terminal": true,
				},
				map[string]any{
					"handle": []any{
						map[string]any{
							"handler":     "static_response",
							"status_code": 403,
							"body":        "Forbidden: unrecognized Host header.",
						},
					},
					"terminal": true,
				},
			},
		}

		if r.HTTPSEnabled && r.Domain != "" {
			hp := r.HTTPSPort
			if hp <= 0 {
				hp = 443
			}
			httpsSubjects = append(httpsSubjects, r.Domain)
			httpsByPort[hp] = append(httpsByPort[hp], map[string]any{
				"match": []any{
					map[string]any{
						"host": []string{r.Domain},
					},
				},
				"handle": []any{
					map[string]any{
						"handler": "subroute",
						"routes":  subroutes,
					},
				},
				"terminal": true,
			})
		}
	}

	// Group HTTPS virtual hosts by port (443 or permanent :8443 fallback) using Caddy internal TLS.
	if len(httpsByPort) > 0 {
		ports := make([]int, 0, len(httpsByPort))
		for p := range httpsByPort {
			ports = append(ports, p)
		}
		sort.Ints(ports)
		for _, hp := range ports {
			servers[fmt.Sprintf("https_%d", hp)] = map[string]any{
				"listen": []string{fmt.Sprintf("127.0.0.1:%d", hp)},
				"automatic_https": map[string]any{
					"disable_redirects": true,
				},
				"routes": httpsByPort[hp],
			}
		}
	}

	// Ephemeral localhost-only Adminer routes (strictly outside site public/ and never on preview listeners).
	sortedAdminers := append([]AdminerRoute(nil), adminers...)
	sort.Slice(sortedAdminers, func(i, j int) bool { return sortedAdminers[i].Slug < sortedAdminers[j].Slug })
	for _, a := range sortedAdminers {
		upstreams := make([]any, 0, len(a.FastCGIUpstreams))
		for _, u := range a.FastCGIUpstreams {
			upstreams = append(upstreams, map[string]any{"dial": u})
		}
		fcgiEnv := map[string]string{
			"SLEEK_LOCAL_ONLY": "1",
			"SLEEK_SITE_SLUG":  a.Slug,
		}
		for k, v := range a.FastCGIEnv {
			fcgiEnv[k] = v
		}
		servers["adminer_"+a.Slug] = map[string]any{
			"listen": []string{fmt.Sprintf("127.0.0.1:%d", a.Port)},
			"automatic_https": map[string]any{
				"disable": true,
			},
			"routes": []any{
				map[string]any{
					"match": []any{
						map[string]any{
							"host": []string{"127.0.0.1", "localhost"},
						},
					},
					"handle": []any{
						map[string]any{
							"handler": "subroute",
							"routes": []any{
								map[string]any{
									"handle": []any{
										map[string]any{
											"handler": "vars",
											"root":    filepath.ToSlash(a.WrapperDir),
										},
									},
								},
								map[string]any{
									"handle": []any{
										map[string]any{
											"handler": "rewrite",
											"uri":     "/index.php",
										},
									},
									"match": []any{
										map[string]any{
											"path": []string{"/", ""},
										},
									},
								},
								map[string]any{
									"handle": []any{
										map[string]any{
											"handler": "reverse_proxy",
											"transport": map[string]any{
												"protocol":   "fastcgi",
												"split_path": []string{".php"},
												"env":        fcgiEnv,
											},
											"upstreams": upstreams,
										},
									},
									"match": []any{
										map[string]any{
											"path": []string{"*.php"},
										},
									},
								},
								map[string]any{
									"handle": []any{
										map[string]any{
											"handler":     "static_response",
											"status_code": 403,
											"body":        "Forbidden",
										},
									},
								},
							},
						},
					},
					"terminal": true,
				},
				map[string]any{
					"handle": []any{
						map[string]any{
							"handler":     "static_response",
							"status_code": 403,
							"body":        "Forbidden: unrecognized Host header.",
						},
					},
					"terminal": true,
				},
			},
		}
	}

	// Dedicated isolated hardened preview listeners (never mount Adminer; omit SLEEK_LOCAL_ONLY; block xmlrpc & autologin).
	sortedPreviews := append([]PreviewRoute(nil), previews...)
	sort.Slice(sortedPreviews, func(i, j int) bool { return sortedPreviews[i].Slug < sortedPreviews[j].Slug })
	for _, p := range sortedPreviews {
		subroutes := buildHardenedPreviewSubroutes(p)
		servers["preview_"+p.Slug] = map[string]any{
			"listen": []string{fmt.Sprintf("127.0.0.1:%d", p.Port)},
			"automatic_https": map[string]any{
				"disable": true,
			},
			"routes": []any{
				map[string]any{
					"handle": []any{
						map[string]any{
							"handler": "subroute",
							"routes":  subroutes,
						},
					},
					"terminal": true,
				},
			},
		}
	}

	errLogPath := filepath.Join(m.Paths.LogsDir, "caddy-error.log")
	apps := map[string]any{
		"http": map[string]any{
			"servers": servers,
		},
	}
	if len(httpsSubjects) > 0 {
		sort.Strings(httpsSubjects)
		apps["pki"] = map[string]any{
			"certificate_authorities": map[string]any{
				"local": map[string]any{
					// Never block hidden background caddy.exe waiting for a Windows UAC/CertMgr prompt.
					// Trust installation is performed explicitly via `domains.TrustLocalCA` / `slpress domain --https`.
					"install_trust": false,
				},
			},
		}
		apps["tls"] = map[string]any{
			"automation": map[string]any{
				"policies": []any{
					map[string]any{
						"subjects": httpsSubjects,
						"issuers": []any{
							map[string]any{
								"module": "internal",
							},
						},
					},
				},
			},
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
					"writer": map[string]any{
						"output":       "file",
						"filename":     filepath.ToSlash(errLogPath),
						"roll":         true,
						"roll_size_mb": 10,
						"roll_keep":    2,
					},
				},
			},
		},
		"apps": apps,
	}

	raw, err := json.MarshalIndent(cfg, "", "  ")
	return raw, adminEndpoint, err
}

// buildAllowedSiteHosts returns the strict Host header allowlist for a local site HTTP listener
// to prevent DNS rebinding attacks (never applied to preview tunnel listeners).
func buildAllowedSiteHosts(r SiteRoute) []string {
	hosts := []string{"127.0.0.1", "localhost"}
	dom := strings.TrimSpace(r.Domain)
	if dom != "" && !strings.EqualFold(dom, "127.0.0.1") && !strings.EqualFold(dom, "localhost") {
		hosts = append(hosts, dom)
	}
	return hosts
}

// sensitivePathDenyPatterns blocks dotfiles (.ht.sqlite, .env, .git/*), debug logs,
// SQL dumps, backup/editor files, SQLite database dirs, and wp-config* on all listeners.
var sensitivePathDenyPatterns = []string{
	"/.*",
	"*/.*",
	"/debug.log*",
	"*/debug.log*",
	"*.sql",
	"*.sql.gz",
	"*.bak",
	"*.old",
	"*~",
	"*.log",
	"/wp-content/database",
	"/wp-content/database/*",
	"/wp-config*",
	"*/wp-config*",
}

// previewAllowedStaticExtensions restricts preview file_server to safe static web assets only.
var previewAllowedStaticExtensions = []string{
	"*.css", "*.js", "*.mjs", "*.map",
	"*.png", "*.jpg", "*.jpeg", "*.gif", "*.webp", "*.avif", "*.svg", "*.ico",
	"*.woff", "*.woff2", "*.ttf", "*.otf", "*.eot",
	"*.pdf", "*.mp4", "*.webm",
	"*.json", "*.xml", "*.txt",
}

func buildSensitivePathDenyRoute() map[string]any {
	return map[string]any{
		"match": []any{
			map[string]any{
				"path": sensitivePathDenyPatterns,
			},
		},
		"handle": []any{
			map[string]any{
				"handler":     "static_response",
				"status_code": 403,
				"body":        "Forbidden",
			},
		},
		"terminal": true,
	}
}

func buildWordPressSubroutes(r SiteRoute) []any {
	upstreams := make([]any, 0, len(r.FastCGIUpstreams))
	for _, u := range r.FastCGIUpstreams {
		upstreams = append(upstreams, map[string]any{"dial": u})
	}

	fastCGIEnv := map[string]string{
		"SLEEK_LOCAL_ONLY": "1",
		"SLEEK_SITE_SLUG":  r.Slug,
	}
	for k, v := range r.FastCGIEnv {
		fastCGIEnv[k] = v
	}

	return []any{
		buildSensitivePathDenyRoute(),
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "vars",
					"root":    filepath.ToSlash(r.PublicDir),
				},
			},
		},
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "static_response",
					"headers": map[string]any{
						"Location": []string{"./{http.request.orig_uri.path.file_escaped}/{http.request.orig_uri.prefixed_query}"},
					},
					"status_code": 308,
				},
			},
			"match": []any{
				map[string]any{
					"file": map[string]any{
						"try_files": []string{"{http.request.uri.path}/index.php"},
					},
					"not": []any{
						map[string]any{
							"path": []string{"*/"},
						},
					},
				},
			},
		},
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "rewrite",
					"uri":     "{http.matchers.file.relative}",
				},
			},
			"match": []any{
				map[string]any{
					"file": map[string]any{
						"split_path": []string{".php"},
						"try_files":  []string{"{http.request.uri.path}", "{http.request.uri.path}/index.php", "index.php"},
						"try_policy": "first_exist_fallback",
					},
				},
			},
		},
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "reverse_proxy",
					"load_balancing": map[string]any{
						"selection_policy": map[string]any{
							"policy": "least_conn",
						},
						"try_duration": 1000000000, // 1s
						"try_interval": 50000000,   // 50ms
					},
					"transport": map[string]any{
						"protocol":   "fastcgi",
						"split_path": []string{".php"},
						"env":        fastCGIEnv,
					},
					"upstreams": upstreams,
				},
			},
			"match": []any{
				map[string]any{
					"path": []string{"*.php"},
				},
			},
		},
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "file_server",
				},
			},
		},
	}
}

func buildHardenedPreviewSubroutes(p PreviewRoute) []any {
	upstreams := make([]any, 0, len(p.FastCGIUpstreams))
	for _, u := range p.FastCGIUpstreams {
		upstreams = append(upstreams, map[string]any{"dial": u})
	}

	// Defense in depth: NEVER inject SLEEK_LOCAL_ONLY or SLEEK_LOGIN_TOKEN_FILE on preview listeners!
	fastCGIEnv := map[string]string{
		"SLEEK_PREVIEW_ACTIVE": "1",
		"SLEEK_SITE_SLUG":      p.Slug,
	}
	for k, v := range p.FastCGIEnv {
		if k == "SLEEK_LOCAL_ONLY" || k == "SLEEK_LOGIN_TOKEN_FILE" {
			continue
		}
		fastCGIEnv[k] = v
	}

	sub := make([]any, 0, 10)
	// 1. Default HTTP Basic Auth gate (protects every path including xmlrpc/static assets unless --no-auth).
	if p.BasicAuthUser != "" && p.BasicAuthHash != "" {
		sub = append(sub, map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "authentication",
					"providers": map[string]any{
						"http_basic": map[string]any{
							"accounts": []any{
								map[string]any{
									"username": p.BasicAuthUser,
									"password": p.BasicAuthHash,
								},
							},
							"hash": map[string]any{
								"algorithm": "bcrypt",
							},
							"hash_cache": map[string]any{},
							"realm":      "SleekLocal Preview",
						},
					},
				},
			},
		})
	}

	// 2. Block xmlrpc.php with HTTP 403 Forbidden.
	sub = append(sub, map[string]any{
		"match": []any{
			map[string]any{
				"path": []string{"/xmlrpc.php", "*/xmlrpc.php"},
			},
		},
		"handle": []any{
			map[string]any{
				"handler":     "static_response",
				"status_code": 403,
				"body":        "xmlrpc.php is blocked on SleekLocal preview links.",
			},
		},
		"terminal": true,
	})

	// 3. Block auto-login query param and paths with HTTP 403 Forbidden.
	sub = append(sub, map[string]any{
		"match": []any{
			map[string]any{
				"query": map[string][]string{
					"sleek_autologin": {"*"},
				},
			},
			map[string]any{
				"path": []string{"/sleek-autologin*", "*/sleek-autologin*"},
			},
		},
		"handle": []any{
			map[string]any{
				"handler":     "static_response",
				"status_code": 403,
				"body":        "Auto-login is disabled on SleekLocal preview links.",
			},
		},
		"terminal": true,
	})

	// 4. Block sensitive paths (dotfiles, .ht.sqlite, debug.log, backups, SQL dumps, wp-config*) BEFORE try_files / file_server.
	sub = append(sub, buildSensitivePathDenyRoute())

	// 5. Standard WordPress root + try_files + FastCGI (without SLEEK_LOCAL_ONLY) + safe static allowlist file_server.
	sub = append(sub,
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "vars",
					"root":    filepath.ToSlash(p.PublicDir),
				},
			},
		},
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "static_response",
					"headers": map[string]any{
						"Location": []string{"./{http.request.orig_uri.path.file_escaped}/{http.request.orig_uri.prefixed_query}"},
					},
					"status_code": 308,
				},
			},
			"match": []any{
				map[string]any{
					"file": map[string]any{
						"try_files": []string{"{http.request.uri.path}/index.php"},
					},
					"not": []any{
						map[string]any{
							"path": []string{"*/"},
						},
					},
				},
			},
		},
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "rewrite",
					"uri":     "{http.matchers.file.relative}",
				},
			},
			"match": []any{
				map[string]any{
					"file": map[string]any{
						"split_path": []string{".php"},
						"try_files":  []string{"{http.request.uri.path}", "{http.request.uri.path}/index.php", "index.php"},
						"try_policy": "first_exist_fallback",
					},
				},
			},
		},
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler": "reverse_proxy",
					"load_balancing": map[string]any{
						"selection_policy": map[string]any{
							"policy": "least_conn",
						},
						"try_duration": 1000000000,
						"try_interval": 50000000,
					},
					"transport": map[string]any{
						"protocol":   "fastcgi",
						"split_path": []string{".php"},
						"env":        fastCGIEnv,
					},
					"upstreams": upstreams,
				},
			},
			"match": []any{
				map[string]any{
					"path": []string{"*.php"},
				},
			},
		},
		map[string]any{
			"match": []any{
				map[string]any{
					"path": previewAllowedStaticExtensions,
				},
			},
			"handle": []any{
				map[string]any{
					"handler": "file_server",
				},
			},
			"terminal": true,
		},
		map[string]any{
			"handle": []any{
				map[string]any{
					"handler":     "static_response",
					"status_code": 403,
					"body":        "Forbidden: file type not allowed on SleekLocal preview links.",
				},
			},
			"terminal": true,
		},
	)
	return sub
}

// SyncRoutes atomically replaces the active site route map with routes and starts or reloads Caddy
// so every running site is guaranteed to have a live route after a Caddy crash or restart.
func (s *Service) SyncRoutes(ctx context.Context, routes []SiteRoute) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.routes
	next := make(map[string]SiteRoute, len(routes))
	for _, r := range routes {
		next[r.Slug] = r
	}
	s.routes = next
	if len(s.routes) == 0 && len(s.adminers) == 0 && len(s.previews) == 0 {
		return s.stopLocked(ctx)
	}
	if err := s.applyRoutesLocked(ctx); err != nil {
		s.routes = prev
		s.lastErr = err.Error()
		return err
	}
	s.lastErr = ""
	return nil
}

// UpsertRoute adds or updates a site route and starts or live-reloads Caddy over AF_UNIX.
// Returns reload/start duration in ms.
func (s *Service) UpsertRoute(ctx context.Context, route SiteRoute) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	startT := time.Now()
	prev, hadPrev := s.routes[route.Slug]
	s.routes[route.Slug] = route

	if err := s.applyRoutesLocked(ctx); err != nil {
		// Roll back in-memory route map on failure.
		if hadPrev {
			s.routes[route.Slug] = prev
		} else {
			delete(s.routes, route.Slug)
		}
		s.lastErr = err.Error()
		return 0, err
	}
	s.lastErr = ""
	return time.Since(startT).Milliseconds(), nil
}

// RemoveRoute removes a site route (and any Adminer/Preview route for that slug); reloads Caddy if other routes remain or stops Caddy cleanly if none remain.
func (s *Service) RemoveRoute(ctx context.Context, slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.routes, slug)
	delete(s.adminers, slug)
	delete(s.previews, slug)
	if len(s.routes) == 0 && len(s.adminers) == 0 && len(s.previews) == 0 {
		return s.stopLocked(ctx)
	}
	if s.proc != nil && s.proc.Running() {
		return s.applyRoutesLocked(ctx)
	}
	return nil
}

// UpsertPreviewRoute adds or updates an isolated hardened preview listener and reloads Caddy.
func (s *Service) UpsertPreviewRoute(ctx context.Context, route PreviewRoute) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, hadPrev := s.previews[route.Slug]
	s.previews[route.Slug] = route
	if err := s.applyRoutesLocked(ctx); err != nil {
		if hadPrev {
			s.previews[route.Slug] = prev
		} else {
			delete(s.previews, route.Slug)
		}
		s.lastErr = err.Error()
		return err
	}
	s.lastErr = ""
	return nil
}

// RemovePreviewRoute removes a hardened preview listener cleanly.
func (s *Service) RemovePreviewRoute(ctx context.Context, slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.previews, slug)
	if len(s.routes) == 0 && len(s.adminers) == 0 && len(s.previews) == 0 {
		return s.stopLocked(ctx)
	}
	if s.proc != nil && s.proc.Running() {
		return s.applyRoutesLocked(ctx)
	}
	return nil
}

// UpsertAdminerRoute adds or updates an isolated localhost-only Adminer route and reloads Caddy.
func (s *Service) UpsertAdminerRoute(ctx context.Context, route AdminerRoute) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, hadPrev := s.adminers[route.Slug]
	s.adminers[route.Slug] = route
	if err := s.applyRoutesLocked(ctx); err != nil {
		if hadPrev {
			s.adminers[route.Slug] = prev
		} else {
			delete(s.adminers, route.Slug)
		}
		s.lastErr = err.Error()
		return err
	}
	s.lastErr = ""
	return nil
}

// RemoveAdminerRoute removes an ephemeral Adminer route cleanly.
func (s *Service) RemoveAdminerRoute(ctx context.Context, slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.adminers, slug)
	if len(s.routes) == 0 && len(s.adminers) == 0 && len(s.previews) == 0 {
		return s.stopLocked(ctx)
	}
	if s.proc != nil && s.proc.Running() {
		return s.applyRoutesLocked(ctx)
	}
	return nil
}

// OwnsHTTPSPort reports whether SleekLocal's running Caddy already listens on hp for an active HTTPS site.
func (s *Service) OwnsHTTPSPort(hp int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc == nil || !s.proc.Running() {
		return false
	}
	for _, r := range s.routes {
		if r.HTTPSEnabled {
			p := r.HTTPSPort
			if p <= 0 {
				p = 443
			}
			if p == hp {
				return true
			}
		}
	}
	return false
}

// Stop gracefully stops Caddy (via empty Content-Type POST /stop per hardening) and cleans up admin.sock.
func (s *Service) Stop(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes = make(map[string]SiteRoute)
	s.adminers = make(map[string]AdminerRoute)
	s.previews = make(map[string]PreviewRoute)
	return s.stopLocked(ctx)
}

func (s *Service) previewSliceLocked() []PreviewRoute {
	out := make([]PreviewRoute, 0, len(s.previews))
	for _, r := range s.previews {
		out = append(out, r)
	}
	return out
}

func (s *Service) routeSliceLocked() []SiteRoute {
	out := make([]SiteRoute, 0, len(s.routes))
	for _, r := range s.routes {
		out = append(out, r)
	}
	return out
}

func (s *Service) adminerSliceLocked() []AdminerRoute {
	out := make([]AdminerRoute, 0, len(s.adminers))
	for _, r := range s.adminers {
		out = append(out, r)
	}
	return out
}

func (s *Service) applyRoutesLocked(ctx context.Context) error {
	if _, err := os.Stat(s.mgr.CaddyBinary()); err != nil {
		return ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("Caddy binary not found at %s.", s.mgr.CaddyBinary()),
			"Run `slpress init` to install default runtimes.",
			false,
		)
	}

	routes := s.routeSliceLocked()
	adminers := s.adminerSliceLocked()
	previews := s.previewSliceLocked()

	// If Caddy is already running, live-reload over the admin endpoint.
	// On Windows 10, Caddy's AF_UNIX admin server can occasionally hit a 10s admin-server
	// shutdown timeout or wsarecv reset across consecutive reloads; if that happens,
	// transparently fall back to localhost enforce_origin: true mode.
	if s.proc != nil && s.proc.Running() {
		cfgBytes, _, err := s.mgr.BuildSitesConfig(s.mode, routes, adminers, previews...)
		if err != nil {
			return err
		}
		if err := os.WriteFile(s.mgr.Paths.CaddyConfigFile, cfgBytes, 0o600); err != nil {
			return err
		}
		client := s.mgr.adminHTTPClient(s.mode)
		reloadErr := s.mgr.adminPost(client, s.mode, "/load", "application/json", cfgBytes)
		client.CloseIdleConnections()
		if reloadErr == nil {
			return nil
		}
		if s.mode == TransportUnixSocket {
			_ = s.stopLocked(ctx)
			if fbErr := s.startWithModeLocked(ctx, TransportLocalhostFallback, routes); fbErr == nil {
				return nil
			}
		}
		return fmt.Errorf("caddy live reload over %s failed: %w", s.endpoint, reloadErr)
	}

	// Start Caddy fresh: prefer AF_UNIX, fall back to enforce_origin localhost if sun_path >= 104 or AF_UNIX fails.
	mode := TransportUnixSocket
	if len(s.mgr.Paths.CaddyAdminSock) >= 104 {
		mode = TransportLocalhostFallback
	}
	if err := s.startWithModeLocked(ctx, mode, routes); err != nil {
		if mode == TransportUnixSocket {
			if fbErr := s.startWithModeLocked(ctx, TransportLocalhostFallback, routes); fbErr == nil {
				return nil
			}
		}
		return err
	}
	return nil
}

func (s *Service) startWithModeLocked(ctx context.Context, mode TransportMode, routes []SiteRoute) error {
	if err := os.MkdirAll(s.mgr.Paths.CaddyServiceDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(s.mgr.Paths.CaddyDataDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(s.mgr.Paths.LogsDir, 0o700); err != nil {
		return err
	}

	if mode == TransportUnixSocket {
		_ = os.Remove(s.mgr.Paths.CaddyAdminSock)
	}

	cfgBytes, endpoint, err := s.mgr.BuildSitesConfig(mode, routes, s.adminerSliceLocked(), s.previewSliceLocked()...)
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.mgr.Paths.CaddyConfigFile, cfgBytes, 0o600); err != nil {
		return err
	}

	stderrPath := filepath.Join(s.mgr.Paths.LogsDir, "caddy-process.log")
	logFile, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}

	// Zero-risk Go runtime memory dieting for caddy.exe (keeps Caddy RSS compact on low-RAM PCs).
	caddyEnv := s.mgr.Paths.CaddyEnv()
	caddyEnv["GOGC"] = "50"
	caddyEnv["GOMEMLIMIT"] = "24MiB"

	proc, err := s.job.StartProcess(supervisor.ProcessSpec{
		ExePath: s.mgr.CaddyBinary(),
		Args:    []string{"run", "--config", s.mgr.Paths.CaddyConfigFile},
		Dir:     s.mgr.Paths.CaddyServiceDir,
		Env:     supervisor.MergeEnv(os.Environ(), caddyEnv),
		Stdout:  logFile,
		Stderr:  logFile,
	})
	if err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start caddy.exe: %w", err)
	}

	if err := s.waitForAdminReady(ctx, mode, proc, 15*time.Second); err != nil {
		_ = proc.Terminate()
		<-proc.WaitCh()
		_ = logFile.Close()
		if mode == TransportUnixSocket {
			_ = os.Remove(s.mgr.Paths.CaddyAdminSock)
		}
		return fmt.Errorf("caddy admin endpoint %s did not become ready: %w", endpoint, err)
	}

	s.proc = proc
	s.logFile = logFile
	s.mode = mode
	s.endpoint = endpoint
	return nil
}

func (s *Service) waitForAdminReady(ctx context.Context, mode TransportMode, proc *supervisor.ManagedProcess, timeout time.Duration) error {
	client := s.mgr.adminHTTPClient(mode)
	defer client.CloseIdleConnections()

	var url, origin string
	if mode == TransportUnixSocket {
		url = "http://unix/config/"
	} else {
		addr := fmt.Sprintf("127.0.0.1:%d", s.mgr.FallbackPort)
		url = "http://" + addr + "/config/"
		origin = "http://" + addr
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case exitErr := <-proc.WaitCh():
			return fmt.Errorf("caddy exited early: %v", exitErr)
		default:
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for caddy admin readiness (%s)", mode)
}

func (s *Service) stopLocked(ctx context.Context) error {
	if s.proc == nil {
		if s.mode == TransportUnixSocket {
			_ = os.Remove(s.mgr.Paths.CaddyAdminSock)
		}
		return nil
	}
	proc := s.proc
	logFile := s.logFile
	mode := s.mode
	s.proc = nil
	s.logFile = nil

	if proc.Running() {
		// empty Content-Type on POST /stop + DisableKeepAlives for < 100ms graceful shutdown.
		client := s.mgr.adminHTTPClient(mode)
		if stopErr := s.mgr.adminPost(client, mode, "/stop", "", nil); stopErr != nil {
			_ = proc.Terminate()
		}
		client.CloseIdleConnections()

		select {
		case <-proc.WaitCh():
		case <-time.After(5 * time.Second):
			_ = proc.Terminate()
			<-proc.WaitCh()
		}
	}

	if mode == TransportUnixSocket {
		_ = os.Remove(s.mgr.Paths.CaddyAdminSock)
	}
	if logFile != nil {
		_ = logFile.Close()
	}
	return nil
}

// Status returns live Caddy status and measured Working Set RSS.
func (s *Service) Status() ipc.ServiceStatusInfo {
	s.mu.Lock()
	defer s.mu.Unlock()

	info := ipc.ServiceStatusInfo{
		Name:      "caddy",
		Endpoint:  s.endpoint,
		Transport: string(s.mode),
		DataDir:   s.mgr.Paths.CaddyDataDir,
		LastError: s.lastErr,
	}
	if s.proc != nil && s.proc.Running() {
		info.Running = true
		info.PID = s.proc.PID()
		info.RSSMB = supervisor.ProcessRSSMB(info.PID)
	}
	return info
}

// Endpoint returns the active Caddy admin endpoint string.
func (s *Service) Endpoint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.endpoint
}

// PID returns the active caddy.exe PID or 0 if stopped.
func (s *Service) PID() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != nil && s.proc.Running() {
		return s.proc.PID()
	}
	return 0
}

// CheckSiteHTTP performs a quick local HTTP probe against a running site's port.
// Uses HEAD (zero body write aborts in Caddy logs) with an 8s timeout to accommodate cold HDD OPcache builds.
func CheckSiteHTTP(ctx context.Context, port int) (reachable bool, statusCode int, latencyMs int64) {
	return CheckSiteHTTPTarget(ctx, port, "", false, 0)
}

// CheckSiteHTTPTarget probes a running site cleanly, preferring canonical HTTPS loopback when enabled
// and following up to 5 local redirects so WordPress HTTPS sites report HTTP 200 instead of 301.
func CheckSiteHTTPTarget(ctx context.Context, port int, domain string, httpsEnabled bool, httpsPort int) (reachable bool, statusCode int, latencyMs int64) {
	dom := strings.TrimSpace(domain)
	targetURL := fmt.Sprintf("http://127.0.0.1:%d/", port)
	if httpsEnabled && dom != "" {
		hp := httpsPort
		if hp <= 0 {
			hp = 443
		}
		if hp == 443 {
			targetURL = fmt.Sprintf("https://%s/", dom)
		} else {
			targetURL = fmt.Sprintf("https://%s:%d/", dom, hp)
		}
	}

	dialer := &net.Dialer{Timeout: 3 * time.Second}
	tr := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			// Local loopback probe only: dials strictly 127.0.0.1 even if Caddy's local Root CA
			// isn't yet installed in the Windows trust store.
			InsecureSkipVerify: true, //nolint:gosec
		},
		DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
			host, p, splitErr := net.SplitHostPort(addr)
			if splitErr != nil {
				return nil, splitErr
			}
			if strings.EqualFold(host, "127.0.0.1") || strings.EqualFold(host, "localhost") || (dom != "" && strings.EqualFold(host, dom)) {
				return dialer.DialContext(dctx, network, net.JoinHostPort("127.0.0.1", p))
			}
			return nil, fmt.Errorf("refusing non-local probe host %q", host)
		},
	}
	client := &http.Client{
		Timeout:   8 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			h := req.URL.Hostname()
			if strings.EqualFold(h, "127.0.0.1") || strings.EqualFold(h, "localhost") || (dom != "" && strings.EqualFold(h, dom)) {
				return nil
			}
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()

	t0 := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, targetURL, nil)
	if err != nil {
		return false, 0, 0
	}
	resp, err := client.Do(req)
	if err != nil {
		// Fall back to direct port probe if HTTPS listener failed transiently.
		if httpsEnabled && dom != "" {
			req2, err2 := http.NewRequestWithContext(ctx, http.MethodHead, fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
			if err2 == nil {
				if resp2, doErr := client.Do(req2); doErr == nil {
					_ = resp2.Body.Close()
					return true, resp2.StatusCode, time.Since(t0).Milliseconds()
				}
			}
		}
		return false, 0, time.Since(t0).Milliseconds()
	}
	_ = resp.Body.Close()
	return true, resp.StatusCode, time.Since(t0).Milliseconds()
}

// Unused helper guard for strings package if needed.
var _ = strings.TrimSpace
