package mail

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"sync"
	"time"
)

const (
	// MaxMessageBytes enforces the 10 MB per-message cap.
	MaxMessageBytes = 10 * 1024 * 1024
	// DefaultSMTPPort is the preferred localhost SMTP catcher port.
	DefaultSMTPPort = 1025
	// MaxMessagesPerSite and MaxMessageAgeDays enforce bounded inbox storage.
	MaxMessagesPerSite = 500
	MaxMessageAgeDays  = 14
)

// CapturedMessage represents a parsed local email ready to be persisted in state.db.
type CapturedMessage struct {
	SiteSlug   string
	Sender     string
	Recipients string
	Subject    string
	BodyText   string
	BodyHTML   string
	RawSize    int64
	ReceivedAt string
}

// Sink persists accepted local emails and checks known site slugs.
type Sink interface {
	HasSite(ctx context.Context, slug string) bool
	StoreMail(ctx context.Context, msg CapturedMessage) error
}

// Server is a lightweight pure-Go local-only SMTP catcher (~1-2 MB RAM).
type Server struct {
	sink     Sink
	listener net.Listener
	port     int

	mu      sync.Mutex
	running bool
	lastErr string
	wg      sync.WaitGroup
	stopCh  chan struct{}
}

// Start launches the SMTP catcher strictly on 127.0.0.1:<port>, automatically falling back
// within [preferredPort..1099] if preferredPort is occupied. Returns (server, actualPort, fellBack, error).
func Start(preferredPort int, sink Sink) (*Server, int, bool, error) {
	if preferredPort <= 0 || preferredPort > 65535 {
		preferredPort = DefaultSMTPPort
	}
	if sink == nil {
		return nil, 0, false, errors.New("smtp sink is required")
	}

	var (
		ln       net.Listener
		port     int
		fellBack bool
		err      error
	)

	ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferredPort))
	if err == nil {
		port = preferredPort
	} else {
		fellBack = true
		startRange := 1025
		endRange := 1099
		for p := startRange; p <= endRange; p++ {
			if p == preferredPort {
				continue
			}
			ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
			if err == nil {
				port = p
				break
			}
		}
		if ln == nil {
			// Final fallback: ephemeral localhost port.
			ln, err = net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return nil, 0, true, fmt.Errorf("bind local SMTP catcher on 127.0.0.1: %w", err)
			}
			port = ln.Addr().(*net.TCPAddr).Port
		}
	}

	s := &Server{
		sink:     sink,
		listener: ln,
		port:     port,
		running:  true,
		stopCh:   make(chan struct{}),
	}

	s.wg.Add(1)
	go s.acceptLoop()
	return s, port, fellBack, nil
}

// Port returns the bound 127.0.0.1 port.
func (s *Server) Port() int {
	if s == nil {
		return 0
	}
	return s.port
}

// Running reports whether the SMTP catcher is actively accepting local connections.
func (s *Server) Running() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// LastError returns the most recent non-fatal accept error, if any.
func (s *Server) LastError() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// Stop closes the listener and waits for active SMTP sessions to finish.
func (s *Server) Stop() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = false
	close(s.stopCh)
	ln := s.listener
	s.mu.Unlock()

	err := ln.Close()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	return err
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.stopCh:
				return
			default:
			}
			s.mu.Lock()
			s.lastErr = err.Error()
			s.mu.Unlock()
			time.Sleep(50 * time.Millisecond)
			continue
		}
		// Defense in depth: strictly accept loopback connections only.
		if !isLoopbackConn(conn) {
			_ = conn.Close()
			continue
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleConn(c)
		}(conn)
	}
}

func isLoopbackConn(c net.Conn) bool {
	ta, ok := c.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return false
	}
	return ta.IP.IsLoopback()
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))

	r := bufio.NewReaderSize(conn, 16*1024)
	w := bufio.NewWriter(conn)
	writeLine := func(line string) error {
		if _, err := w.WriteString(line + "\r\n"); err != nil {
			return err
		}
		return w.Flush()
	}

	if err := writeLine("220 127.0.0.1 ESMTP SleekLocal Mail Catcher"); err != nil {
		return
	}

	var (
		authUser string
		mailFrom string
		rcptTo   []string
	)

	for {
		_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
		rawLine, err := readSMTPLine(r, 8192)
		if err != nil {
			return
		}
		line := strings.TrimRight(rawLine, "\r\n")
		if line == "" {
			continue
		}

		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			_ = writeLine("250-127.0.0.1")
			_ = writeLine(fmt.Sprintf("250-SIZE %d", MaxMessageBytes))
			_ = writeLine("250-AUTH PLAIN LOGIN")
			_ = writeLine("250 8BITMIME")
		case strings.HasPrefix(upper, "HELO"):
			_ = writeLine("250 127.0.0.1")
		case strings.HasPrefix(upper, "AUTH "):
			user, authErr := handleSMTPAuth(line, r, writeLine)
			if authErr != nil {
				_ = writeLine("535 5.7.8 Authentication failed")
			} else {
				authUser = sanitizeSiteHint(user)
				_ = writeLine("235 2.7.0 Authentication successful")
			}
		case strings.HasPrefix(upper, "MAIL FROM:"):
			mailFrom = extractAngleAddr(line[len("MAIL FROM:"):])
			rcptTo = nil
			_ = writeLine("250 2.1.0 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			addr := extractAngleAddr(line[len("RCPT TO:"):])
			if addr != "" {
				rcptTo = append(rcptTo, addr)
			}
			_ = writeLine("250 2.1.5 OK")
		case upper == "DATA":
			if err := writeLine("354 End data with <CR><LF>.<CR><LF>"); err != nil {
				return
			}
			rawData, oversized, dataErr := readSMTPData(r, MaxMessageBytes)
			if dataErr != nil {
				return
			}
			if oversized {
				mailFrom = ""
				rcptTo = nil
				_ = writeLine("552 5.3.4 Message size exceeds fixed maximum message size (10 MB)")
				continue
			}
			code, msg := s.processMessage(mailFrom, rcptTo, authUser, rawData)
			mailFrom = ""
			rcptTo = nil
			_ = writeLine(fmt.Sprintf("%d %s", code, msg))
		case upper == "RSET":
			mailFrom = ""
			rcptTo = nil
			_ = writeLine("250 2.0.0 OK")
		case upper == "NOOP":
			_ = writeLine("250 2.0.0 OK")
		case upper == "QUIT":
			_ = writeLine("221 2.0.0 Bye")
			return
		default:
			_ = writeLine("502 5.5.1 Command not implemented")
		}
	}
}

func handleSMTPAuth(line string, r *bufio.Reader, writeLine func(string) error) (string, error) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", errors.New("missing auth mechanism")
	}
	mech := strings.ToUpper(fields[1])
	switch mech {
	case "PLAIN":
		var b64 string
		if len(fields) >= 3 {
			b64 = fields[2]
		} else {
			if err := writeLine("334 "); err != nil {
				return "", err
			}
			resp, err := readSMTPLine(r, 4096)
			if err != nil {
				return "", err
			}
			b64 = strings.TrimSpace(resp)
		}
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return "", err
		}
		// Format: [authzid]\x00authcid\x00passwd
		parts := bytes.Split(decoded, []byte{0})
		if len(parts) >= 2 && len(parts[1]) > 0 {
			return string(parts[1]), nil
		}
		if len(parts) >= 1 {
			return string(parts[0]), nil
		}
		return "", nil
	case "LOGIN":
		var userB64 string
		if len(fields) >= 3 {
			userB64 = fields[2]
		} else {
			if err := writeLine("334 VXNlcm5hbWU6"); err != nil {
				return "", err
			}
			resp, err := readSMTPLine(r, 4096)
			if err != nil {
				return "", err
			}
			userB64 = strings.TrimSpace(resp)
		}
		userBytes, err := base64.StdEncoding.DecodeString(userB64)
		if err != nil {
			return "", err
		}
		if err := writeLine("334 UGFzc3dvcmQ6"); err != nil {
			return "", err
		}
		_, err = readSMTPLine(r, 4096)
		if err != nil {
			return "", err
		}
		return string(userBytes), nil
	default:
		return "", fmt.Errorf("unsupported auth mechanism %s", mech)
	}
}

func (s *Server) processMessage(mailFrom string, rcptTo []string, authUser string, raw []byte) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	parsed, err := mail.ReadMessage(bytes.NewReader(raw))
	var (
		siteSlug string
		sender   = mailFrom
		recips   = strings.Join(rcptTo, ", ")
		subject  string
		bodyText string
		bodyHTML string
	)

	if err == nil {
		siteSlug = sanitizeSiteHint(parsed.Header.Get("X-Sleek-Site"))
		if fromHdr := strings.TrimSpace(parsed.Header.Get("From")); fromHdr != "" {
			sender = decodeHeader(fromHdr)
		}
		if toHdr := strings.TrimSpace(parsed.Header.Get("To")); toHdr != "" && recips == "" {
			recips = decodeHeader(toHdr)
		}
		subject = decodeHeader(parsed.Header.Get("Subject"))
		bodyText, bodyHTML = extractBodies(parsed.Header, parsed.Body)
	} else {
		bodyText = string(raw)
	}

	// Fallback to SMTP AUTH username if X-Sleek-Site header was not provided.
	if siteSlug == "" {
		siteSlug = sanitizeSiteHint(authUser)
	}

	// Strictly drop unknown sites.
	if siteSlug == "" || !s.sink.HasSite(ctx, siteSlug) {
		return 550, "5.1.1 Unknown SleekLocal site; message dropped"
	}

	msg := CapturedMessage{
		SiteSlug:   siteSlug,
		Sender:     sender,
		Recipients: recips,
		Subject:    subject,
		BodyText:   bodyText,
		BodyHTML:   bodyHTML,
		RawSize:    int64(len(raw)),
		ReceivedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if storeErr := s.sink.StoreMail(ctx, msg); storeErr != nil {
		return 451, "4.3.0 Temporary local storage failure"
	}
	return 250, "2.0.0 OK accepted for " + siteSlug
}

func extractBodies(hdr mail.Header, body io.Reader) (string, string) {
	ct := hdr.Get("Content-Type")
	if ct == "" {
		b := decodeTransferEncoding(hdr.Get("Content-Transfer-Encoding"), body)
		return strings.TrimSpace(string(b)), ""
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil {
		b := decodeTransferEncoding(hdr.Get("Content-Transfer-Encoding"), body)
		return strings.TrimSpace(string(b)), ""
	}
	mediaType = strings.ToLower(mediaType)
	if strings.HasPrefix(mediaType, "multipart/") && params["boundary"] != "" {
		mr := multipart.NewReader(body, params["boundary"])
		var textParts, htmlParts []string
		for {
			part, pErr := mr.NextPart()
			if pErr != nil {
				break
			}
			pCT := part.Header.Get("Content-Type")
			pType, pParams, _ := mime.ParseMediaType(pCT)
			pType = strings.ToLower(pType)
			if strings.HasPrefix(pType, "multipart/") && pParams["boundary"] != "" {
				nestedHdr := mail.Header{
					"Content-Type": []string{pCT},
				}
				nt, nh := extractBodies(nestedHdr, part)
				if nt != "" {
					textParts = append(textParts, nt)
				}
				if nh != "" {
					htmlParts = append(htmlParts, nh)
				}
				_ = part.Close()
				continue
			}
			decoded := decodeTransferEncoding(part.Header.Get("Content-Transfer-Encoding"), part)
			_ = part.Close()
			switch pType {
			case "text/html":
				htmlParts = append(htmlParts, strings.TrimSpace(string(decoded)))
			case "", "text/plain":
				textParts = append(textParts, strings.TrimSpace(string(decoded)))
			}
		}
		return strings.Join(textParts, "\n"), strings.Join(htmlParts, "\n")
	}

	decoded := decodeTransferEncoding(hdr.Get("Content-Transfer-Encoding"), body)
	if mediaType == "text/html" {
		return "", strings.TrimSpace(string(decoded))
	}
	return strings.TrimSpace(string(decoded)), ""
}

func decodeTransferEncoding(enc string, r io.Reader) []byte {
	enc = strings.ToLower(strings.TrimSpace(enc))
	switch enc {
	case "quoted-printable":
		b, err := io.ReadAll(quotedprintable.NewReader(r))
		if err == nil {
			return b
		}
	case "base64":
		raw, err := io.ReadAll(r)
		if err == nil {
			cleaned := strings.Map(func(c rune) rune {
				if c == '\r' || c == '\n' || c == ' ' || c == '\t' {
					return -1
				}
				return c
			}, string(raw))
			if dec, decErr := base64.StdEncoding.DecodeString(cleaned); decErr == nil {
				return dec
			}
			return raw
		}
	}
	b, _ := io.ReadAll(r)
	return b
}

func decodeHeader(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	dec := new(mime.WordDecoder)
	out, err := dec.DecodeHeader(v)
	if err != nil {
		return v
	}
	return out
}

func readSMTPLine(r *bufio.Reader, maxLen int) (string, error) {
	var buf bytes.Buffer
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return "", err
		}
		if buf.Len()+len(chunk) > maxLen {
			return "", errors.New("smtp command line too long")
		}
		buf.Write(chunk)
		if !isPrefix {
			return buf.String(), nil
		}
	}
}

func readSMTPData(r *bufio.Reader, maxBytes int) ([]byte, bool, error) {
	var buf bytes.Buffer
	oversized := false
	total := 0

	for {
		line, err := r.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		trimmed := strings.TrimRight(string(line), "\r\n")
		if trimmed == "." {
			if oversized {
				return nil, true, nil
			}
			return buf.Bytes(), false, nil
		}
		// RFC 5321 dot-unstuffing.
		if strings.HasPrefix(trimmed, "..") {
			line = line[1:]
		}
		total += len(line)
		if total > maxBytes {
			oversized = true
			buf.Reset()
		} else if !oversized {
			buf.Write(line)
		}
		if errors.Is(err, io.EOF) {
			return nil, oversized, io.EOF
		}
	}
}

func extractAngleAddr(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '<'); i >= 0 {
		if j := strings.IndexByte(s[i+1:], '>'); j >= 0 {
			return strings.TrimSpace(s[i+1 : i+1+j])
		}
	}
	fields := strings.Fields(s)
	if len(fields) > 0 {
		return strings.Trim(fields[0], "<>")
	}
	return ""
}

func sanitizeSiteHint(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if idx := strings.IndexByte(s, '@'); idx > 0 {
		s = s[:idx]
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
