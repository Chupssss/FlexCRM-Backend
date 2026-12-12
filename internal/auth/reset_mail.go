package auth

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/url"

	"FlexCRM-Backend/internal/credentials"
)

// SMTPPasswordResetSender sends a link to the configured frontend over SMTP with STARTTLS.
func SMTPPasswordResetSender(address, username, password, sender, resetURL string) (func(context.Context, string, string) error, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" {
		return nil, errors.New("SMTP_ADDR must contain host and port")
	}
	from, err := credentials.Email(sender)
	if err != nil {
		return nil, errors.New("SMTP_FROM must be a valid email address")
	}
	link, err := url.Parse(resetURL)
	if err != nil || link.Scheme != "https" || link.Hostname() == "" || link.User != nil || link.Fragment != "" {
		return nil, errors.New("PASSWORD_RESET_URL must be an HTTPS URL without a fragment")
	}
	if (username == "") != (password == "") {
		return nil, errors.New("SMTP_USER and SMTP_PASSWORD must be configured together")
	}

	return func(ctx context.Context, recipient, token string) error {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
		if err != nil {
			return err
		}
		defer conn.Close()
		if deadline, ok := ctx.Deadline(); ok {
			if err := conn.SetDeadline(deadline); err != nil {
				return err
			}
		}
		client, err := smtp.NewClient(conn, host)
		if err != nil {
			return err
		}
		if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
		if username != "" {
			if err := client.Auth(smtp.PlainAuth("", username, password, host)); err != nil {
				return err
			}
		}
		if err := client.Mail(from); err != nil {
			return err
		}
		if err := client.Rcpt(recipient); err != nil {
			return err
		}
		body, err := client.Data()
		if err != nil {
			return err
		}

		resetLink := *link
		resetLink.Fragment = "token=" + url.QueryEscape(token)
		_, err = fmt.Fprintf(body, "From: <%s>\r\nTo: <%s>\r\nSubject: FlexCRM password reset\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\nДля сброса пароля в FlexCRM откройте ссылку. Она действует 30 минут.\r\n\r\n%s\r\n\r\nЕсли вы не запрашивали сброс пароля, просто проигнорируйте это письмо.\r\n", from, recipient, resetLink.String())
		if err != nil {
			return err
		}
		return body.Close()
	}, nil
}
