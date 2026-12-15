//go:build windows

package supervisor

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/config"
	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

const (
	// DefaultPHPFCGIMaxRequests prevents the Windows 500-request default cliff while keeping memory bounded.
	DefaultPHPFCGIMaxRequests = 10000
)

// GeneratePHPIni writes an HDD- and low-RAM-tuned php.ini strictly redirecting all temp/session dirs off C:.
// opcache.file_cache is disabled on Windows to prevent 260-char MAX_PATH cache path explosion while
// keeping in-memory OPcache SHM active. All interpolated directives are strictly validated
// against newlines and control characters.
func GeneratePHPIni(paths config.Paths, site config.SiteManifest, sitePaths config.SitePaths) (string, error) {
	if err := config.ValidateSiteManifest(&site); err != nil {
		return "", err
	}
	phpDir := filepath.Join(paths.PHPDir, site.PHPVersion)
	extDir := filepath.Join(phpDir, "ext")
	if _, err := os.Stat(filepath.Join(phpDir, "php-cgi.exe")); err != nil {
		return "", ipc.NewError(
			ipc.CodeRuntimeMissing,
			fmt.Sprintf("PHP %s runtime not found at %s.", site.PHPVersion, phpDir),
			"Run `slpress init` or install the requested PHP branch.",
			false,
		)
	}

	if err := os.MkdirAll(paths.TmpPHP, 0o700); err != nil {
		return "", err
	}
	if err := os.MkdirAll(sitePaths.LogsDir, 0o700); err != nil {
		return "", err
	}

	memLimit := site.MemoryLimit
	maxExec := site.MaxExecutionTime
	uploadMax := site.UploadMaxFilesize
	postMax := site.PostMaxSize
	maxInputVars := site.MaxInputVars

	const customMarker = "; === Custom User Directives (preserved by SleekLocal) ==="
	customBlock := ""
	if existingRaw, err := os.ReadFile(sitePaths.PHPIniFile); err == nil {
		if idx := strings.Index(string(existingRaw), customMarker); idx >= 0 {
			tail := strings.TrimLeft(string(existingRaw)[idx+len(customMarker):], "\r\n")
			if strings.TrimSpace(tail) != "" {
				customBlock = "\n" + tail
				if !strings.HasSuffix(customBlock, "\n") {
					customBlock += "\n"
				}
			}
		}
	}

	// Only enable extensions that actually exist in ext/.
	candidateExts := []string{
		"curl", "exif", "fileinfo", "ftp", "gd", "gettext", "intl",
		"mbstring", "mysqli", "openssl", "pdo_mysql", "pdo_sqlite",
		"soap", "sockets", "sodium", "sqlite3", "xsl", "zip",
	}
	var extLines strings.Builder
	for _, ext := range candidateExts {
		dll := filepath.Join(extDir, "php_"+ext+".dll")
		if _, err := os.Stat(dll); err == nil {
			extLines.WriteString("extension=" + ext + "\n")
		}
	}
	if site.ImagickEnabled {
		imagickDLL := filepath.Join(paths.ImagickDir, site.PHPVersion, "php_imagick.dll")
		if _, err := os.Stat(imagickDLL); err == nil {
			extLines.WriteString(`extension="` + filepath.ToSlash(imagickDLL) + `"` + "\n")
		}
	}
	opcacheLine := ""
	if _, err := os.Stat(filepath.Join(extDir, "php_opcache.dll")); err == nil {
		opcacheLine = "zend_extension=opcache\n"
	}

	xdebugBlock := ""
	if site.XdebugEnabled {
		xdebugDLL := filepath.Join(paths.XdebugDir, site.PHPVersion, "php_xdebug.dll")
		if _, err := os.Stat(xdebugDLL); err == nil {
			xdebugBlock = fmt.Sprintf(`
[xdebug]
zend_extension = %s
xdebug.mode = debug
xdebug.start_with_request = yes
xdebug.client_host = 127.0.0.1
xdebug.client_port = 9003
xdebug.log_level = 0
`, `"`+filepath.ToSlash(xdebugDLL)+`"`)
		}
	}

	quote := func(p string) string { return `"` + filepath.ToSlash(p) + `"` }
	ini := fmt.Sprintf(`; SleekLocal HDD & Low-RAM Tuned php.ini for site %s (PHP %s)
[PHP]
engine = On
short_open_tag = Off
expose_php = Off
max_execution_time = %d
max_input_time = 120
max_input_vars = %d
memory_limit = %s
error_reporting = E_ALL
display_errors = Off
display_startup_errors = Off
log_errors = On
error_log = %s
post_max_size = %s
upload_max_filesize = %s
max_file_uploads = 50
cgi.fix_pathinfo = 1
date.timezone = UTC

; Mandatory C:-Clean Redirects
sys_temp_dir = %s
upload_tmp_dir = %s
session.save_path = %s

; Windows HDD Speed Win
realpath_cache_size = 4096K
realpath_cache_ttl = 600

; Extensions
extension_dir = %s
%s%s
[opcache]
opcache.enable = 1
opcache.enable_cli = 0
opcache.memory_consumption = 32
opcache.interned_strings_buffer = 8
opcache.max_accelerated_files = 10000
opcache.validate_timestamps = 1
opcache.revalidate_freq = 1
; opcache.file_cache intentionally disabled on Windows to prevent 260-char MAX_PATH deletion failures
%s
%s%s`,
		site.Slug, site.PHPVersion,
		maxExec, maxInputVars, memLimit, quote(sitePaths.PHPErrorLog),
		postMax, uploadMax,
		quote(paths.TmpPHP), quote(paths.TmpPHP), quote(paths.TmpPHP),
		quote(extDir), extLines.String(), opcacheLine,
		xdebugBlock,
		customMarker, customBlock,
	)

	if err := os.WriteFile(sitePaths.PHPIniFile, []byte(ini), 0o600); err != nil {
		if os.IsPermission(err) || strings.Contains(strings.ToLower(err.Error()), "access is denied") {
			return "", ipc.NewError(
				ipc.CodeInvalidArgument,
				fmt.Sprintf("php.ini (%s) is read-only or not writable.", sitePaths.PHPIniFile),
				fmt.Sprintf("Remove the read-only attribute (e.g. `attrib -R \"%s\"`) or grant write permissions and retry.", sitePaths.PHPIniFile),
				false,
			)
		}
		return "", fmt.Errorf("write %s: %w", sitePaths.PHPIniFile, err)
	}
	return sitePaths.PHPIniFile, nil
}

// PHPPoolSnapshot reports live worker pool state and respawn metrics.
type PHPPoolSnapshot struct {
	WorkersTarget  int
	WorkersRunning int
	PIDs           []uint32
	Ports          []int
	Respawns       uint64
	LastRespawnMs  int64
	RAMMB          float64
	PHPIniPath     string
}

type phpWorker struct {
	mu   sync.Mutex
	port int
	proc *ManagedProcess
}

// PHPPool supervises N php-cgi.exe workers for a single WordPress site inside slpressd's Job Object.
type PHPPool struct {
	slug        string
	phpCGIExe   string
	phpDir      string
	phpIniPath  string
	imagickDir  string
	tmpPHPDir   string
	maxRequests int
	job         *Job

	workers       []*phpWorker
	respawns      atomic.Uint64
	lastRespawnMs atomic.Int64

	cancel context.CancelFunc
	wg     sync.WaitGroup
	mu     sync.Mutex
	stopped bool
}

// StartPHPPool generates php.ini, allocates N localhost FastCGI ports, starts supervised php-cgi.exe workers,
// and waits until every worker is accepting FastCGI connections.
// StartPHPPool launches a supervised FastCGI PHP-CGI worker pool after regenerating php.ini.
func StartPHPPool(
	parentCtx context.Context,
	paths config.Paths,
	site config.SiteManifest,
	sitePaths config.SitePaths,
	workerCount int,
	job *Job,
) (*PHPPool, error) {
	return StartPHPPoolWithOptions(parentCtx, paths, site, sitePaths, workerCount, job, false)
}

// StartPHPPoolWithOptions launches a supervised FastCGI PHP-CGI worker pool.
// When preserveExistingIni is true and sitePaths.PHPIniFile already exists on disk,
// it reuses the user's edited php.ini verbatim instead of regenerating it.
func StartPHPPoolWithOptions(
	parentCtx context.Context,
	paths config.Paths,
	site config.SiteManifest,
	sitePaths config.SitePaths,
	workerCount int,
	job *Job,
	preserveExistingIni bool,
) (*PHPPool, error) {
	if workerCount <= 0 {
		workerCount = 2
	}
	iniPath := sitePaths.PHPIniFile
	if !preserveExistingIni {
		var err error
		iniPath, err = GeneratePHPIni(paths, site, sitePaths)
		if err != nil {
			return nil, err
		}
	} else if fi, statErr := os.Stat(iniPath); statErr != nil || fi.IsDir() {
		var err error
		iniPath, err = GeneratePHPIni(paths, site, sitePaths)
		if err != nil {
			return nil, err
		}
	}

	phpDir := filepath.Join(paths.PHPDir, site.PHPVersion)
	phpCGI := filepath.Join(phpDir, "php-cgi.exe")
	maxReqs := DefaultPHPFCGIMaxRequests
	if envVal := strings.TrimSpace(os.Getenv("SLEEK_TEST_PHP_MAX_REQUESTS")); envVal != "" {
		if n, err := strconv.Atoi(envVal); err == nil && n > 0 {
			maxReqs = n
		}
	}

	// Reserve distinct free ports.
	ports := make([]int, 0, workerCount)
	used := make(map[int]struct{}, workerCount)
	for len(ports) < workerCount {
		p, pErr := PickFreeLocalPort()
		if pErr != nil {
			return nil, fmt.Errorf("allocate php-cgi port: %w", pErr)
		}
		if _, dup := used[p]; dup {
			continue
		}
		used[p] = struct{}{}
		ports = append(ports, p)
	}

	imagickDir := ""
	if site.ImagickEnabled {
		cand := filepath.Join(paths.ImagickDir, site.PHPVersion)
		if fi, err := os.Stat(filepath.Join(cand, "php_imagick.dll")); err == nil && !fi.IsDir() {
			imagickDir = cand
		}
	}

	poolCtx, cancel := context.WithCancel(parentCtx)
	pool := &PHPPool{
		slug:        site.Slug,
		phpCGIExe:   phpCGI,
		phpDir:      phpDir,
		phpIniPath:  iniPath,
		imagickDir:  imagickDir,
		tmpPHPDir:   paths.TmpPHP,
		maxRequests: maxReqs,
		job:         job,
		workers:     make([]*phpWorker, len(ports)),
		cancel:      cancel,
	}

	// Start each worker synchronously first so StartPHPPool returns only once all workers are listening.
	for i, port := range ports {
		w := &phpWorker{port: port}
		pool.workers[i] = w

		proc, err := pool.spawnWorkerProcess(port)
		if err != nil {
			_ = pool.Stop()
			return nil, fmt.Errorf("start php-cgi worker %d for %s: %w", i, site.Slug, err)
		}
		w.proc = proc

		if err := waitTCPListening(poolCtx, fmt.Sprintf("127.0.0.1:%d", port), proc, 5*time.Second); err != nil {
			_ = pool.Stop()
			return nil, fmt.Errorf("php-cgi worker %d for %s failed to listen on 127.0.0.1:%d: %w", i, site.Slug, port, err)
		}

		// Launch dedicated supervisor loop for this worker.
		pool.wg.Add(1)
		go pool.superviseWorker(poolCtx, w)
	}

	return pool, nil
}

func (p *PHPPool) spawnWorkerProcess(port int) (*ManagedProcess, error) {
	overrides := map[string]string{
		"PHP_FCGI_MAX_REQUESTS": strconv.Itoa(p.maxRequests),
		"PHP_FCGI_CHILDREN":     "0", // Supervisor manages individual processes cleanly on Windows
		"PHPRC":                 filepath.Dir(p.phpIniPath),
		"TEMP":                  p.tmpPHPDir,
		"TMP":                   p.tmpPHPDir,
	}
	if p.imagickDir != "" {
		curPath := os.Getenv("PATH")
		if curPath != "" {
			overrides["PATH"] = p.imagickDir + string(os.PathListSeparator) + curPath
		} else {
			overrides["PATH"] = p.imagickDir
		}
		overrides["MAGICK_CODER_MODULE_PATH"] = p.imagickDir
		overrides["MAGICK_CODER_FILTER_PATH"] = p.imagickDir
		cfgDir := filepath.Join(p.imagickDir, "config")
		if fi, err := os.Stat(cfgDir); err == nil && fi.IsDir() {
			overrides["MAGICK_CONFIGURE_PATH"] = cfgDir
		}
	}
	env := MergeEnv(os.Environ(), overrides)
	return p.job.StartProcess(ProcessSpec{
		ExePath: p.phpCGIExe,
		Args: []string{
			"-b", fmt.Sprintf("127.0.0.1:%d", port),
			"-c", p.phpIniPath,
		},
		Dir: p.phpDir,
		Env: env,
	})
}

func (p *PHPPool) superviseWorker(ctx context.Context, w *phpWorker) {
	defer p.wg.Done()

	backoff := 50 * time.Millisecond
	const maxBackoff = 5 * time.Second

	for {
		w.mu.Lock()
		proc := w.proc
		w.mu.Unlock()

		if proc == nil {
			return
		}

		startedAt := time.Now()
		select {
		case <-ctx.Done():
			_ = proc.Terminate()
			<-proc.WaitCh()
			return
		case <-proc.WaitCh():
			// Process exited (either PHP_FCGI_MAX_REQUESTS recycle or unexpected crash).
		}

		if ctx.Err() != nil {
			return
		}

		// Normal recycle or long-lived exit: respawn immediately (< 50ms target!) without sleep.
		// Rapid crash loop (< 2s uptime): apply exponential backoff so CPU isn't pegged.
		uptime := time.Since(startedAt)
		if uptime >= 2*time.Second {
			backoff = 50 * time.Millisecond
		} else {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}

		respawnStart := time.Now()
		newProc, err := p.spawnWorkerProcess(w.port)
		if err != nil {
			// Retry with backoff if spawn transiently failed.
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			continue
		}

		w.mu.Lock()
		w.proc = newProc
		w.mu.Unlock()

		_ = waitTCPListening(ctx, fmt.Sprintf("127.0.0.1:%d", w.port), newProc, 2*time.Second)
		p.respawns.Add(1)
		p.lastRespawnMs.Store(time.Since(respawnStart).Milliseconds())
	}
}

// Upstreams returns the Caddy FastCGI dial addresses ("127.0.0.1:<port>") for all workers.
func (p *PHPPool) Upstreams() []string {
	if p == nil {
		return nil
	}
	out := make([]string, 0, len(p.workers))
	for _, w := range p.workers {
		if w == nil {
			continue
		}
		out = append(out, fmt.Sprintf("127.0.0.1:%d", w.port))
	}
	return out
}

// Snapshot returns live worker PIDs, ports, respawn counts, and measured Working Set RSS.
func (p *PHPPool) Snapshot() PHPPoolSnapshot {
	if p == nil {
		return PHPPoolSnapshot{}
	}
	pids := make([]uint32, 0, len(p.workers))
	ports := make([]int, 0, len(p.workers))
	running := 0
	for _, w := range p.workers {
		if w == nil {
			continue
		}
		ports = append(ports, w.port)
		w.mu.Lock()
		proc := w.proc
		w.mu.Unlock()
		if proc != nil && proc.Running() {
			running++
			pids = append(pids, proc.PID())
		}
	}
	return PHPPoolSnapshot{
		WorkersTarget:  len(p.workers),
		WorkersRunning: running,
		PIDs:           pids,
		Ports:          ports,
		Respawns:       p.respawns.Load(),
		LastRespawnMs:  p.lastRespawnMs.Load(),
		RAMMB:          SumRSSMB(pids...),
		PHPIniPath:     p.phpIniPath,
	}
}

// Stop cleanly shuts down all supervised workers and waits for every supervisor goroutine to exit.
func (p *PHPPool) Stop() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return nil
	}
	p.stopped = true
	p.mu.Unlock()

	if p.cancel != nil {
		p.cancel()
	}
	for _, w := range p.workers {
		if w == nil {
			continue
		}
		w.mu.Lock()
		proc := w.proc
		w.mu.Unlock()
		if proc != nil {
			_ = proc.Terminate()
		}
	}
	p.wg.Wait()
	return nil
}

func waitTCPListening(ctx context.Context, addr string, proc *ManagedProcess, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-proc.WaitCh():
			return fmt.Errorf("process exited before listening: %v", err)
		default:
		}
		conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(15 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for TCP %s", addr)
}
