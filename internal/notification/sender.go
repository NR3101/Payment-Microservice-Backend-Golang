package notification

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"time"
)

// A Sender delivers messages to users. In prod it is an email provider's API; for dev we are using Mailpit
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// SMTP sends message via an SMTP server.
type SMTP struct {
	Addr string // host:port
	From string // sender's email address
}

// Send sends m. A 5xx reply like "no such mailbox", is permanent. Anything else is retriable.
func (s SMTP) Send(ctx context.Context, m Message) error {
	err := s.send(ctx, m)
	var reply *textproto.Error
	if errors.As(err, &reply) && reply.Code >= 500 {
		return Permanent(err)
	}
	return err
}

// send sends m via SMTP. It returns a *textproto.Error for any SMTP reply that isn't 250 OK.
func (s SMTP) send(ctx context.Context, m Message) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", s.Addr)
	if err != nil {
		return fmt.Errorf("smtp: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		// net/smtp knows nothing about context.Context, so we have to set the deadline on the connection ourselves.
		conn.SetDeadline(deadline)
	}
	host, _, _ := net.SplitHostPort(s.Addr)
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("smtp: %w", err)
	}
	if err := c.Mail(s.From); err != nil {
		return err
	}
	if err := c.Rcpt(m.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(format(s.From, m)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// format formats m into an email. It's Message-ID is based on the event ID, so that if we retry sending the same message, the email provider will recognize it as a duplicate and not send it again.
func format(from string, m Message) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: Payments <%s>\r\nTo: %s\r\nSubject: %s\r\n", from, m.To, m.Subject)
	fmt.Fprintf(&b, "Message-ID: <%s@payments.example>\r\n", m.EventID)
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Content-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", m.Body)
	return b.Bytes()
}
