package infrastructure

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/domain"
)

type SMTPSender interface {
	Send(ctx context.Context, from string, to []string, message []byte) error
}

type SMTPEmailMessageProvider struct {
	host        string
	port        int
	username    string
	password    string
	fromAddress string
	fromName    string
	sender      SMTPSender
	usage       application.MessageUsagePublisher
}

func (p *SMTPEmailMessageProvider) WithUsagePublisher(usage application.MessageUsagePublisher) *SMTPEmailMessageProvider {
	p.usage = usage
	return p
}

func NewSMTPEmailMessageProvider(host string, port int, username, password, fromAddress, fromName string) *SMTPEmailMessageProvider {
	return NewSMTPEmailMessageProviderWithSender(
		host, port, username, password, fromAddress, fromName,
		&netSMTPSender{
			host:     strings.TrimSpace(host),
			port:     port,
			username: strings.TrimSpace(username),
			password: strings.TrimSpace(password),
		},
	)
}

func NewSMTPEmailMessageProviderWithSender(host string, port int, username, password, fromAddress, fromName string, sender SMTPSender) *SMTPEmailMessageProvider {
	from := strings.TrimSpace(fromAddress)
	if from == "" {
		from = strings.TrimSpace(username)
	}
	name := strings.TrimSpace(fromName)
	if name == "" {
		name = "FleetPro"
	}
	return &SMTPEmailMessageProvider{
		host:        strings.TrimSpace(host),
		port:        port,
		username:    strings.TrimSpace(username),
		password:    strings.TrimSpace(password),
		fromAddress: from,
		fromName:    name,
		sender:      sender,
	}
}

func (p *SMTPEmailMessageProvider) Send(ctx context.Context, tenantID string, channel, recipient, content string) (string, error) {
	trimmedChannel := strings.TrimSpace(channel)
	if trimmedChannel != "" && !strings.EqualFold(trimmedChannel, "email") {
		return domain.StatusFailed, fmt.Errorf("unsupported notification channel: %s", channel)
	}
	if err := p.validateConfiguration(); err != nil {
		return domain.StatusFailed, err
	}

	address, err := mail.ParseAddress(strings.TrimSpace(recipient))
	if err != nil {
		return domain.StatusFailed, fmt.Errorf("invalid email recipient: %w", err)
	}
	subject, body := splitSubjectAndBody(content)
	if strings.TrimSpace(body) == "" {
		return domain.StatusFailed, errors.New("content is required")
	}

	attachments := domain.AttachmentsFrom(ctx)
	if err := domain.ValidateAttachments(attachments); err != nil {
		return domain.StatusFailed, err
	}

	message := p.buildMessage(address.Address, subject, body, domain.ContentTypeFrom(ctx), attachments)
	if err := p.sender.Send(ctx, p.fromAddress, []string{address.Address}, message); err != nil {
		return domain.StatusFailed, fmt.Errorf("send email: %w", err)
	}
	publishUsage(ctx, p.usage, tenantID, domain.MessageUsageRecorded{
		Channel: "email", Provider: "smtp", Parts: 1, Outcome: domain.SMSOutcomeAccepted, OccurredAt: time.Now().UTC(),
	})
	return domain.StatusSent, nil
}

func (p *SMTPEmailMessageProvider) validateConfiguration() error {
	if p.host == "" || p.port == 0 || p.fromAddress == "" {
		return domain.NotConfigured("email provider is not configured; set SMTP_HOST, SMTP_PORT, and SMTP_FROM_ADDRESS")
	}
	return nil
}

func (p *SMTPEmailMessageProvider) buildMessage(recipient, subject, body, contentType string, attachments []domain.Attachment) []byte {
	mimeType := "text/plain"
	if contentType == domain.ContentTypeHTML {
		mimeType = "text/html"
	}
	from := (&mail.Address{Name: p.fromName, Address: p.fromAddress}).String()
	headers := []string{
		"From: " + from,
		"To: " + recipient,
		"Subject: " + mime.QEncoding.Encode("utf-8", subject),
		"Date: " + time.Now().UTC().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
	}
	bodyHeaders := []string{
		"Content-Type: " + mimeType + "; charset=\"utf-8\"",
		"Content-Transfer-Encoding: 8bit",
	}
	if len(attachments) == 0 {
		headers = append(headers, bodyHeaders...)
		return []byte(strings.Join(headers, "\r\n") + "\r\n\r\n" + normalizeLineEndings(body) + "\r\n")
	}

	boundary := "tm-" + randomBoundary()
	headers = append(headers, "Content-Type: multipart/mixed; boundary=\""+boundary+"\"")
	var out strings.Builder
	out.WriteString(strings.Join(headers, "\r\n") + "\r\n\r\n")
	out.WriteString("--" + boundary + "\r\n")
	out.WriteString(strings.Join(bodyHeaders, "\r\n") + "\r\n\r\n")
	out.WriteString(normalizeLineEndings(body) + "\r\n")
	for _, attachment := range attachments {
		filename := mime.QEncoding.Encode("utf-8", attachment.Filename)
		out.WriteString("--" + boundary + "\r\n")
		out.WriteString("Content-Type: " + attachment.ContentType + "; name=\"" + filename + "\"\r\n")
		out.WriteString("Content-Transfer-Encoding: base64\r\n")
		out.WriteString("Content-Disposition: attachment; filename=\"" + filename + "\"\r\n\r\n")
		writeBase64Lines(&out, attachment.Data)
	}
	out.WriteString("--" + boundary + "--\r\n")
	return []byte(out.String())
}

func randomBoundary() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func writeBase64Lines(out *strings.Builder, data []byte) {
	encoded := base64.StdEncoding.EncodeToString(data)
	for len(encoded) > 76 {
		out.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	if encoded != "" {
		out.WriteString(encoded + "\r\n")
	}
}

func splitSubjectAndBody(content string) (string, string) {
	normalized := strings.ReplaceAll(strings.TrimSpace(content), "\r\n", "\n")
	if subject, body, found := strings.Cut(normalized, "\n\n"); found {
		trimmedSubject := strings.TrimSpace(subject)
		if trimmedSubject != "" && !strings.Contains(trimmedSubject, "\n") {
			return trimmedSubject, strings.TrimSpace(body)
		}
	}
	return "FleetPro notification", normalized
}

func normalizeLineEndings(body string) string {
	return strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
}

const implicitTLSPort = 465

type netSMTPSender struct {
	host     string
	port     int
	username string
	password string
}

func (s *netSMTPSender) Send(ctx context.Context, from string, to []string, message []byte) error {
	address := net.JoinHostPort(s.host, fmt.Sprintf("%d", s.port))

	tlsConfig := &tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12}
	dialer := &net.Dialer{Timeout: 10 * time.Second}

	var conn net.Conn
	var err error
	if s.port == implicitTLSPort {
		conn, err = tls.DialWithDialer(dialer, "tcp", address, tlsConfig)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return fmt.Errorf("dial smtp %s: %w", address, err)
	}

	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer func() { _ = client.Close() }()

	if s.port != implicitTLSPort {
		if ok, _ := client.Extension("STARTTLS"); ok {
			// ServerName makes TLS verify the relay certificate against the intended host.
			if err := client.StartTLS(tlsConfig); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
		}
	}

	if s.username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.username, s.password, s.host)); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := client.Mail(from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, recipient := range to {
		if err := client.Rcpt(recipient); err != nil {
			return fmt.Errorf("smtp rcpt to: %w", err)
		}
	}

	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := writer.Write(message); err != nil {
		_ = writer.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}

	return client.Quit()
}
