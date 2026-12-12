// Package mail moves finished messages to a mail server or to Microsoft. Transport and protocol
// work is left to libraries: go-mail for SMTP, golang.org/x/oauth2 for the sign-in at Microsoft.
// What a message says, whether it is sent at all and the log of what happened are the business
// of the application.
package mail

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	gomail "github.com/wneessen/go-mail"
)

// Message is a plain-text message, ready to be sent.
type Message struct {
	From      string
	FromName  string
	ReplyTo   string
	To        []string
	Subject   string
	Body      string
	MessageID string
	Date      time.Time
}

// ParseAddress validates a single mail address and returns it in its bare form.
func ParseAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return "", errors.New("invalid address")
	}
	a, err := mail.ParseAddress(raw)
	if err != nil || !strings.Contains(a.Address, "@") {
		return "", errors.New("invalid address")
	}
	return a.Address, nil
}

// ParseRecipients splits a list separated by commas, semicolons or line breaks.
func ParseRecipients(raw string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' }) {
		if strings.TrimSpace(part) == "" {
			continue
		}
		addr, err := ParseAddress(part)
		if err != nil {
			return nil, fmt.Errorf("invalid address: %s", strings.TrimSpace(part))
		}
		if !seen[strings.ToLower(addr)] {
			seen[strings.ToLower(addr)] = true
			out = append(out, addr)
		}
	}
	return out, nil
}

// NewMessageID returns a Message-ID in the domain of the sender address.
func NewMessageID(from string) string {
	domain := "localhost"
	if i := strings.LastIndex(from, "@"); i >= 0 && i < len(from)-1 {
		domain = from[i+1:]
	}
	b := make([]byte, 16)
	rand.Read(b)
	return "<" + hex.EncodeToString(b) + "@" + domain + ">"
}

// build turns the message into a go-mail message. Every message is marked as sent
// automatically, so mail systems neither answer nor forward it as from a person.
func (m Message) build() (*gomail.Msg, error) {
	msg := gomail.NewMsg(gomail.WithNoDefaultUserAgent())
	if err := msg.FromFormat(m.FromName, m.From); err != nil {
		return nil, Fail("mail_errors.invalid_sender", err)
	}
	if err := msg.To(m.To...); err != nil {
		return nil, Fail("mail_errors.invalid_recipient", err)
	}
	if m.ReplyTo != "" {
		if err := msg.ReplyTo(m.ReplyTo); err != nil {
			return nil, Fail("mail_errors.invalid_reply_to", err)
		}
	}
	msg.Subject(strings.Join(strings.Fields(m.Subject), " "))
	msg.SetBodyString(gomail.TypeTextPlain, m.Body)
	msg.SetGenHeader("Auto-Submitted", "auto-generated")
	if m.MessageID != "" {
		msg.SetMessageIDWithValue(strings.Trim(m.MessageID, "<>"))
	}
	if !m.Date.IsZero() {
		msg.SetDateWithValue(m.Date)
	} else {
		msg.SetDate()
	}
	return msg, nil
}

// MIME renders the complete message with its header.
func (m Message) MIME() ([]byte, error) {
	msg, err := m.build()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if _, err := msg.WriteTo(&buf); err != nil {
		return nil, Fail("mail_errors.render", err)
	}
	return buf.Bytes(), nil
}

// Error is a failure in delivering mail. Key names the text in the language pack; Detail is
// what the server or service answered, shortened.
type Error struct {
	Key    string
	Detail string
	Cause  error
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return e.Key
	}
	return e.Key + ": " + e.Detail
}

func (e *Error) Unwrap() error { return e.Cause }

// Fail creates an error with the text of key and the answer contained in cause.
func Fail(key string, cause error) *Error {
	e := &Error{Key: key, Cause: cause}
	if cause != nil {
		var inner *Error
		if errors.As(cause, &inner) && inner.Key == "" {
			e.Detail = inner.Detail
		} else {
			e.Detail = strings.Join(strings.Fields(cause.Error()), " ")
		}
		if len(e.Detail) > 300 {
			e.Detail = e.Detail[:300]
		}
	}
	return e
}

// answer wraps a text the server or service answered.
func answer(text string) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return &Error{Detail: strings.TrimSpace(text)}
}
