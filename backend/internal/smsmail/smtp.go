// Package smsmail forwards newly received messages from a verified eSIM profile.
package smsmail

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

type Settings struct {
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	Username string `json:"username"`
	From     string `json:"from"`
	To       string `json:"to"`
}

func (s Settings) normalized() Settings {
	s.Host = strings.ToLower(strings.TrimSpace(s.Host))
	s.Username = strings.TrimSpace(s.Username)
	s.From = strings.TrimSpace(s.From)
	s.To = strings.TrimSpace(s.To)
	return s
}

func (s Settings) validate() error {
	if s.Host == "" || strings.ContainsAny(s.Host, "/@?#\\ \t\r\n") || (strings.Contains(s.Host, ":") && net.ParseIP(s.Host) == nil) {
		return errors.New("请输入 SMTP 服务器主机名")
	}
	if s.Port < 1 || s.Port > 65535 || (s.Security != "tls" && s.Security != "starttls") {
		return errors.New("请选择 TLS 或 STARTTLS，并填写有效端口")
	}
	if s.Username == "" || strings.ContainsAny(s.Username, "\r\n\x00") {
		return errors.New("请输入发件账号的 SMTP 用户名")
	}
	for _, address := range []string{s.From, s.To} {
		parsed, err := mail.ParseAddress(address)
		if err != nil || parsed.Address != address || strings.ContainsAny(address, "\r\n") {
			return errors.New("发件邮箱和收件邮箱均需填写一个完整邮箱地址")
		}
	}
	return nil
}

func (s Settings) sameLogin(other Settings) bool {
	return s.Host == other.Host && s.Port == other.Port && s.Security == other.Security && s.Username == other.Username
}

type Message struct {
	ID       string    `json:"id"`
	Sender   string    `json:"sender"`
	Body     string    `json:"body"`
	Received time.Time `json:"received"`
}

func (m Message) email(s Settings) string {
	subject := mime.QEncoding.Encode("UTF-8", "DJOneHub · eSIM 短信")
	body := fmt.Sprintf("发件号码：%s\n接收时间：%s\n\n%s", m.Sender, m.Received.Local().Format("2006-01-02 15:04:05 -07:00"), m.Body)
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	var out strings.Builder
	fmt.Fprintf(&out, "From: %s\r\nTo: %s\r\nDate: %s\r\nMessage-ID: <%s@djonehub.local>\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n",
		s.From, s.To, time.Now().Format(time.RFC1123Z), m.ID, subject)
	for len(encoded) > 76 {
		out.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	out.WriteString(encoded + "\r\n")
	return out.String()
}

// Some providers advertise LOGIN without PLAIN. Both are offered only after verified TLS.
type loginAuth struct{ username, password string }

func (a loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("SMTP 连接未加密")
	}
	return "LOGIN", nil, nil
}

func (a loginAuth) Next(challenge []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(challenge))) {
	case "username:", "username":
		return []byte(a.username), nil
	case "password:", "password":
		return []byte(a.password), nil
	default:
		return nil, errors.New("SMTP LOGIN 响应无效")
	}
}

var errCredentials = errors.New("SMTP 认证失败，请检查用户名及邮箱授权码并重新保存")
var errUncertain = errors.New("SMTP 最终确认中断，请先检查收件箱")

func deliver(ctx context.Context, s Settings, password string, m Message, tlsConfig *tls.Config) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(s.Host, strconv.Itoa(s.Port)))
	if err != nil {
		return errors.New("无法连接 SMTP 服务器，请检查主机、端口和网络")
	}
	return submitSMTP(ctx, conn, s, password, m, tlsConfig)
}

func submitSMTP(ctx context.Context, conn net.Conn, s Settings, password string, m Message, tlsConfig *tls.Config) error {
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	raw := conn
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	config := tlsConfig.Clone()
	config.ServerName = s.Host
	if s.Security == "tls" {
		encrypted := tls.Client(conn, config)
		if err := encrypted.HandshakeContext(ctx); err != nil {
			return errors.New("SMTP TLS 握手或证书校验失败")
		}
		conn = encrypted
	}
	client, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return errors.New("SMTP 服务器没有返回有效欢迎响应")
	}
	defer client.Close()
	if s.Security == "starttls" {
		if err := client.StartTLS(config); err != nil {
			return errors.New("SMTP STARTTLS 升级或证书校验失败")
		}
	}
	ok, mechanisms := client.Extension("AUTH")
	if !ok {
		return errors.New("SMTP 服务器未提供账号认证")
	}
	var auth smtp.Auth
	for _, name := range strings.Fields(strings.ToUpper(mechanisms)) {
		switch name {
		case "PLAIN":
			auth = smtp.PlainAuth("", s.Username, password, s.Host)
		case "LOGIN":
			if auth == nil {
				auth = loginAuth{s.Username, password}
			}
		}
	}
	if auth == nil {
		return errors.New("SMTP 服务器未提供 PLAIN 或 LOGIN 认证")
	}
	if err := client.Auth(auth); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) && reply.Code >= 500 {
			return errCredentials
		}
		return errors.New("SMTP 认证暂时失败，将稍后重试")
	}
	if err := client.Mail(s.From); err != nil {
		return errors.New("SMTP 服务器拒绝发件邮箱")
	}
	if err := client.Rcpt(s.To); err != nil {
		return errors.New("SMTP 服务器拒绝收件邮箱")
	}
	writer, err := client.Data()
	if err != nil {
		return errors.New("SMTP 服务器拒绝接收邮件内容")
	}
	if _, err := io.WriteString(writer, m.email(s)); err != nil {
		return errors.New("上传邮件内容失败")
	}
	if err := writer.Close(); err != nil {
		var response *textproto.Error
		if errors.As(err, &response) {
			return fmt.Errorf("SMTP 服务器拒绝邮件（%d）", response.Code)
		}
		return errUncertain
	}
	// A 250 after DATA commits the message, even if QUIT subsequently fails.
	_ = client.Quit()
	return nil
}
