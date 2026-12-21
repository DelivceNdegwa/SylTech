// Package messages sends what Syltech says to people: email, SMS (through each ISP's own provider) and the
// dashboard's notifications (apps/mail, apps/sms, apps/notifications). Every message is a database row first; the
// rows still marked "queued" are the to-do list, so nothing is lost on a restart and nothing goes out twice.
package messages

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"html"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"syltech/internal/base"
)

// Held is the note on messages a holding server (SYLD_OUTBOX=hold) didn't send.
const Held = "Not sent: this server holds all messages (SYLD_OUTBOX=hold)."

// Nairobi: Kenya keeps UTC+3 all year, so a fixed zone needs no time-zone database in the binary.
var Nairobi = time.FixedZone("EAT", 3*3600)

// DB is what queueing needs: the pool or an open transaction.
type DB = base.DB

// SMTP is any transactional provider's SMTP (Brevo, Mailgun, SES...). With no Host, emails are only logged:
// development and the test server, which must never mail real people.
type SMTP struct {
	Host, User, Password, From string
	Port                       int
	StartTLS                   bool
}

// Email is one message: a title, lines, an optional button and a footer, in one calm layout.
type Email struct {
	To, Subject, Title, Kind, Dedupe, Footer string
	Lines                                    []string
	Button                                   *[2]string // label, URL
	ISP                                      *string
}

// Cut keeps the first n characters (not bytes).
func Cut(s string, n int) string { return cut(s, n) }

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Text is the plain-text version (some phones and filters prefer it).
func (e Email) Text() string {
	out := []string{e.Title, ""}
	for _, l := range e.Lines {
		if l != "" {
			out = append(out, l)
		}
	}
	if e.Button != nil {
		out = append(out, "", e.Button[0]+": "+e.Button[1])
	}
	if e.Footer != "" {
		out = append(out, "", e.Footer)
	}
	return strings.Join(out, "\n")
}

// HTML is the same layout as apps/mail/render.py: no images, no tracking.
func (e Email) HTML() string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><body style="margin:0;background:#f3f1ec;padding:24px 12px;font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;color:#1f2330">`)
	b.WriteString(`<div style="max-width:520px;margin:0 auto;background:#ffffff;border:1px solid #e4e0d6;border-radius:12px;padding:28px 26px">`)
	b.WriteString(`<p style="margin:0 0 18px;font-size:13px;letter-spacing:.02em;color:#6b6f7b">Syltech Telecom</p>`)
	b.WriteString(`<h1 style="margin:0 0 16px;font-size:20px;line-height:1.3">` + html.EscapeString(e.Title) + `</h1>`)
	for _, l := range e.Lines {
		if l != "" {
			b.WriteString(`<p style="margin:0 0 14px;line-height:1.55">` + html.EscapeString(l) + `</p>`)
		}
	}
	if e.Button != nil {
		u := html.EscapeString(e.Button[1])
		b.WriteString(`<p style="margin:22px 0"><a href="` + u + `" style="background:#1f2330;color:#f4f1ea;padding:11px 18px;border-radius:8px;text-decoration:none;font-weight:600;display:inline-block">` +
			html.EscapeString(e.Button[0]) + `</a></p><p style="margin:0 0 14px;font-size:12px;color:#6b6f7b;word-break:break-all">` + u + `</p>`)
	}
	if e.Footer != "" {
		b.WriteString(`<p style="margin:26px 0 0;font-size:12px;color:#8a8d96">` + html.EscapeString(e.Footer) + `</p>`)
	}
	b.WriteString(`</div></body></html>`)
	return b.String()
}

// QueueEmail records an email; the mailer sends it. False when it was already sent to this person for this event.
func QueueEmail(ctx context.Context, db DB, e Email) (bool, error) {
	to := strings.ToLower(strings.TrimSpace(e.To))
	if to == "" || !strings.Contains(to, "@") {
		return false, nil
	}
	tag, err := db.Exec(ctx, `INSERT INTO mail_email (isp_id, "to", subject, kind, dedupe, text, html, status, error, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'queued', '', now()) ON CONFLICT ("to", dedupe) WHERE dedupe <> '' DO NOTHING`,
		e.ISP, to, cut(e.Subject, 200), e.Kind, cut(e.Dedupe, 80), cut(e.Text(), 8000), cut(e.HTML(), 40000))
	return err == nil && tag.RowsAffected() == 1, err
}

// Mailer sends queued emails, retrying with backoff (30 s, 1, 2, 4 minutes), then marks them failed.
type Mailer struct {
	DB   *pgxpool.Pool
	SMTP SMTP
	Hold bool    // SYLD_OUTBOX=hold: nothing is sent to anyone
	Only *string // tests: one ISP's emails only

	mu    sync.Mutex
	tries map[int64]try
}

type try struct {
	n    int
	next time.Time
}

const mailTries = 5

// Deliver sends what's queued (run every few seconds).
func (m *Mailer) Deliver(ctx context.Context) error {
	rows, err := m.DB.Query(ctx, `SELECT id, "to", subject, text, html FROM mail_email WHERE status = 'queued'
		AND created_at > now() - interval '2 days' AND ($1::uuid IS NULL OR isp_id = $1::uuid) ORDER BY id LIMIT 50`, m.Only)
	if err != nil {
		return err
	}
	type mail struct {
		id                      int64
		to, subject, text, html string
	}
	var due []mail
	now := time.Now()
	m.mu.Lock()
	if m.tries == nil {
		m.tries = map[int64]try{}
	}
	for rows.Next() {
		var x mail
		if err := rows.Scan(&x.id, &x.to, &x.subject, &x.text, &x.html); err != nil {
			m.mu.Unlock()
			rows.Close()
			return err
		}
		if now.After(m.tries[x.id].next) {
			due = append(due, x)
		}
	}
	m.mu.Unlock()
	rows.Close()
	for _, x := range due {
		if m.Hold {
			if _, err := m.DB.Exec(ctx, `UPDATE mail_email SET status = 'failed', error = $2 WHERE id = $1`, x.id, Held); err != nil {
				return err
			}
			continue
		}
		err := m.send(x.to, x.subject, x.text, x.html)
		if err == nil {
			_, err = m.DB.Exec(ctx, `UPDATE mail_email SET status = 'sent', sent_at = now(), error = '' WHERE id = $1`, x.id)
			m.forget(x.id)
			if err != nil {
				return err
			}
			continue
		}
		m.mu.Lock()
		t := m.tries[x.id]
		t.n++
		t.next = time.Now().Add(30 * time.Second << (t.n - 1))
		m.tries[x.id] = t
		m.mu.Unlock()
		if t.n >= mailTries { // SMTP down, rejected, timeout: give up visibly
			m.forget(x.id)
			if _, err := m.DB.Exec(ctx, `UPDATE mail_email SET status = 'failed', error = $2 WHERE id = $1`, x.id, cut(err.Error(), 255)); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// SendNow sends straight away, without the queue: for alerts about the server itself, which must go out even when
// the database (the queue) is what's broken. A holding server (SYLD_OUTBOX=hold) sends nothing.
func (m *Mailer) SendNow(to []string, e Email) error {
	if m.Hold {
		slog.Info("email held (SYLD_OUTBOX=hold)", "subject", e.Subject)
		return nil
	}
	var first error
	for _, addr := range to {
		if err := m.send(addr, e.Subject, e.Text(), e.HTML()); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (m *Mailer) forget(id int64) {
	m.mu.Lock()
	delete(m.tries, id)
	m.mu.Unlock()
}

func (m *Mailer) send(to, subject, text, htmlBody string) error {
	if m.SMTP.Host == "" {
		slog.Info("email not sent (no EMAIL_HOST)", "to", to, "subject", subject)
		return nil
	}
	boundary := make([]byte, 12)
	_, _ = rand.Read(boundary)
	b := hex.EncodeToString(boundary)
	var msg strings.Builder
	fmt.Fprintf(&msg, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\n",
		m.SMTP.From, to, mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z))
	if htmlBody == "" {
		msg.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		msg.WriteString(qp(text))
	} else {
		fmt.Fprintf(&msg, "Content-Type: multipart/alternative; boundary=%s\r\n\r\n", b)
		for _, part := range [][2]string{{"text/plain", text}, {"text/html", htmlBody}} {
			fmt.Fprintf(&msg, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n%s\r\n", b, part[0], qp(part[1]))
		}
		fmt.Fprintf(&msg, "--%s--\r\n", b)
	}
	addr := net.JoinHostPort(m.SMTP.Host, strconv.Itoa(m.SMTP.Port))
	conn, err := net.DialTimeout("tcp", addr, 15*time.Second)
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	var c *smtp.Client
	if m.SMTP.Port == 465 { // implicit TLS
		tc := tls.Client(conn, &tls.Config{ServerName: m.SMTP.Host})
		c, err = smtp.NewClient(tc, m.SMTP.Host)
	} else {
		c, err = smtp.NewClient(conn, m.SMTP.Host)
		if err == nil && m.SMTP.StartTLS {
			err = c.StartTLS(&tls.Config{ServerName: m.SMTP.Host})
		}
	}
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if m.SMTP.User != "" {
		if err := c.Auth(smtp.PlainAuth("", m.SMTP.User, m.SMTP.Password, m.SMTP.Host)); err != nil {
			return err
		}
	}
	from := m.SMTP.From
	if i, j := strings.LastIndex(from, "<"), strings.LastIndex(from, ">"); i >= 0 && j > i {
		from = from[i+1 : j]
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(msg.String())); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func qp(s string) string {
	var b strings.Builder
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write([]byte(s)) // text mode: line ends become CRLF
	_ = w.Close()
	return b.String()
}

// Prune drops emails, SMS and notifications past their keeping time (run daily).
func Prune(ctx context.Context, db *pgxpool.Pool) error {
	for _, q := range []string{
		`DELETE FROM mail_email WHERE id IN (SELECT id FROM mail_email WHERE created_at < now() - interval '90 days' LIMIT 5000)`,
		`DELETE FROM sms_message WHERE id IN (SELECT id FROM sms_message WHERE created_at < now() - interval '400 days' LIMIT 5000)`,
		`DELETE FROM notifications_notification WHERE id IN (SELECT id FROM notifications_notification WHERE created_at < now() - interval '90 days' LIMIT 5000)`,
	} {
		for {
			tag, err := db.Exec(ctx, q)
			if err != nil {
				return err
			}
			if tag.RowsAffected() < 5000 {
				break
			}
		}
	}
	return nil
}
