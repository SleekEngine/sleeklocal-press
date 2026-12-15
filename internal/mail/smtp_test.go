package mail

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/smtp"
	"strings"
	"sync"
	"testing"
)

type memSink struct {
	mu    sync.Mutex
	sites map[string]bool
	msgs  []CapturedMessage
}

func (m *memSink) HasSite(_ context.Context, slug string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sites[slug]
}

func (m *memSink) StoreMail(_ context.Context, msg CapturedMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs = append(m.msgs, msg)
	return nil
}

func TestSMTPCatcherCapturesKnownSiteDropsUnknownAndEnforcesCap(t *testing.T) {
	sink := &memSink{sites: map[string]bool{"demo-site": true}}
	srv, port, _, err := Start(0, sink)
	if err != nil {
		t.Fatalf("Start SMTP server failed: %v", err)
	}
	defer srv.Stop()

	addr := fmt.Sprintf("127.0.0.1:%d", port)

	// 1. Known site via X-Sleek-Site header.
	raw := "From: WordPress <wordpress@demo.test>\r\n" +
		"To: dev@example.com\r\n" +
		"Subject: Password Reset\r\n" +
		"X-Sleek-Site: demo-site\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n\r\n" +
		"Hello from WordPress!"
	if err := smtp.SendMail(addr, nil, "wordpress@demo.test", []string{"dev@example.com"}, []byte(raw)); err != nil {
		t.Fatalf("send known site email failed: %v", err)
	}

	// 2. Known site via AUTH PLAIN username fallback (no X-Sleek-Site header).
	c, err := smtp.Dial(addr)
	if err != nil {
		t.Fatalf("dial SMTP: %v", err)
	}
	authPayload := base64.StdEncoding.EncodeToString([]byte("\x00demo-site\x00unused"))
	id, err := c.Text.Cmd("AUTH PLAIN %s", authPayload)
	if err != nil {
		t.Fatalf("AUTH PLAIN cmd: %v", err)
	}
	c.Text.StartResponse(id)
	if _, _, err := c.Text.ReadResponse(235); err != nil {
		t.Fatalf("AUTH PLAIN response: %v", err)
	}
	c.Text.EndResponse(id)
	if err := c.Mail("noreply@demo.test"); err != nil {
		t.Fatalf("MAIL FROM: %v", err)
	}
	if err := c.Rcpt("user@example.com"); err != nil {
		t.Fatalf("RCPT TO: %v", err)
	}
	wc, err := c.Data()
	if err != nil {
		t.Fatalf("DATA: %v", err)
	}
	_, _ = wc.Write([]byte("Subject: Auth Fallback\r\n\r\nBody via SMTP auth user"))
	if err := wc.Close(); err != nil {
		t.Fatalf("DATA close: %v", err)
	}
	_ = c.Quit()

	// 3. Unknown site must be rejected & dropped (not stored).
	unknownRaw := "From: a@b.test\r\nTo: c@d.test\r\nSubject: Should Drop\r\nX-Sleek-Site: ghost-site\r\n\r\nDrop me"
	if err := smtp.SendMail(addr, nil, "a@b.test", []string{"c@d.test"}, []byte(unknownRaw)); err == nil {
		t.Fatalf("expected unknown site email to be rejected")
	}

	// 4. Oversized (> 10 MB) message must be rejected with 552.
	oversized := "Subject: Huge\r\nX-Sleek-Site: demo-site\r\n\r\n" + strings.Repeat("A", MaxMessageBytes+1024)
	if err := smtp.SendMail(addr, nil, "a@b.test", []string{"c@d.test"}, []byte(oversized)); err == nil || !strings.Contains(err.Error(), "552") {
		t.Fatalf("expected 552 oversized rejection, got: %v", err)
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.msgs) != 2 {
		t.Fatalf("expected exactly 2 stored messages, got %d", len(sink.msgs))
	}
	if sink.msgs[0].SiteSlug != "demo-site" || sink.msgs[0].Subject != "Password Reset" || !strings.Contains(sink.msgs[0].BodyText, "Hello from WordPress!") {
		t.Fatalf("unexpected msg[0]: %+v", sink.msgs[0])
	}
	if sink.msgs[1].SiteSlug != "demo-site" || sink.msgs[1].Subject != "Auth Fallback" {
		t.Fatalf("unexpected msg[1]: %+v", sink.msgs[1])
	}
}
