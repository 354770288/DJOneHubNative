package smsmail

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// An in-memory, certificate-verified SMTP server exercises the wire protocol without sending mail.
func smtpCertificate(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"smtp.example.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

func fakeSMTP(raw net.Conn, cfg *tls.Config, mode string, dropAck bool) error {
	defer raw.Close()
	var conn net.Conn = raw
	if mode == "tls" {
		conn = tls.Server(raw, cfg)
	}
	r := textproto.NewReader(bufio.NewReader(conn))
	reply := func(s string) error { _, err := fmt.Fprint(conn, s+"\r\n"); return err }
	expect := func(prefix string) error {
		line, err := r.ReadLine()
		if err != nil {
			return err
		}
		if !strings.HasPrefix(line, prefix) {
			return fmt.Errorf("expected %s", prefix)
		}
		return nil
	}
	if err := reply("220 localhost"); err != nil {
		return err
	}
	if err := expect("EHLO "); err != nil {
		return err
	}
	if mode == "starttls" {
		if err := reply("250-localhost\r\n250 STARTTLS"); err != nil {
			return err
		}
		if err := expect("STARTTLS"); err != nil {
			return err
		}
		if err := reply("220 ready"); err != nil {
			return err
		}
		conn = tls.Server(raw, cfg)
		r = textproto.NewReader(bufio.NewReader(conn))
		if err := expect("EHLO "); err != nil {
			return err
		}
	}
	if mode == "tls" {
		if err := reply("250-localhost\r\n250 AUTH PLAIN"); err != nil {
			return err
		}
		if err := expect("AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00user\x00fixture"))); err != nil {
			return err
		}
	} else {
		if err := reply("250-localhost\r\n250 AUTH LOGIN"); err != nil {
			return err
		}
		if err := expect("AUTH LOGIN"); err != nil {
			return err
		}
		for _, pair := range [][2]string{{"Username:", "user"}, {"Password:", "fixture"}} {
			if err := reply("334 " + base64.StdEncoding.EncodeToString([]byte(pair[0]))); err != nil {
				return err
			}
			if err := expect(base64.StdEncoding.EncodeToString([]byte(pair[1]))); err != nil {
				return err
			}
		}
	}
	if err := reply("235 OK"); err != nil {
		return err
	}
	for _, cmd := range []string{"MAIL FROM:<me@example.test>", "RCPT TO:<owner@example.test>"} {
		if err := expect(cmd); err != nil {
			return err
		}
		if err := reply("250 OK"); err != nil {
			return err
		}
	}
	if err := expect("DATA"); err != nil {
		return err
	}
	if err := reply("354 continue"); err != nil {
		return err
	}
	data, err := r.ReadDotBytes()
	if err != nil {
		return err
	}
	m, err := mail.ReadMessage(strings.NewReader(string(data)))
	if err != nil {
		return err
	}
	body, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, m.Body))
	if err != nil || !strings.Contains(string(body), "多行\n正文") || m.Header.Get("Message-ID") != "<stable@djonehub.local>" {
		return errors.New("invalid mail body or ID")
	}
	if dropAck {
		return nil
	}
	if err := reply("250 accepted"); err != nil {
		return err
	}
	if err := expect("QUIT"); err != nil {
		return err
	}
	return reply("221 bye")
}

func TestSMTPSubmission(t *testing.T) {
	for _, tc := range []struct {
		mode string
		drop bool
	}{{"tls", false}, {"starttls", false}, {"tls", true}} {
		t.Run(fmt.Sprintf("%s/drop=%v", tc.mode, tc.drop), func(t *testing.T) {
			serverTLS, clientTLS := smtpCertificate(t)
			client, server := net.Pipe()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- fakeSMTP(server, serverTLS, tc.mode, tc.drop) }()
			s := Settings{true, "smtp.example.test", 465, tc.mode, "user", "me@example.test", "owner@example.test"}
			err := submitSMTP(ctx, client, s, "fixture", Message{"stable", "号码", "多行\n正文", time.Now()}, clientTLS)
			if e := <-done; e != nil {
				t.Fatal(e)
			}
			if tc.drop && !errors.Is(err, errUncertain) || !tc.drop && err != nil {
				t.Fatal(err)
			}
		})
	}
}
