// Package pushtest is a stand-in for a browser and its push service, so tests
// can run the real encryption and read what a device would show.
package pushtest

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"my-ticket/server/internal/push"
)

// Device is a browser's side of a subscription: it holds the private key so a test can decrypt.
type Device struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func NewDevice(t testing.TB) Device {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return Device{key: key, auth: []byte(rand.Text()[:16])}
}

func (d Device) Subscription(endpoint string) push.Subscription {
	return push.Subscription{
		Endpoint: endpoint,
		P256dh:   base64.RawURLEncoding.EncodeToString(d.key.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(d.auth),
	}
}

// Decrypt reverses RFC 8291 aes128gcm, the encoding a push service forwards untouched.
func (d Device) Decrypt(t testing.TB, body []byte) []byte {
	t.Helper()
	if len(body) < 21+65 {
		t.Fatalf("short push body: %d bytes", len(body))
	}
	salt, idLen := body[:16], int(body[20])
	sender, err := ecdh.P256().NewPublicKey(body[21 : 21+idLen])
	if err != nil {
		t.Fatalf("sender key: %v", err)
	}
	secret, err := d.key.ECDH(sender)
	if err != nil {
		t.Fatal(err)
	}
	info := append(append([]byte("WebPush: info\x00"), d.key.PublicKey().Bytes()...), sender.Bytes()...)
	ikm, err := hkdf.Key(sha256.New, secret, d.auth, string(info), 32)
	if err != nil {
		t.Fatal(err)
	}
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	record, err := gcm.Open(nil, nonce, body[21+idLen:], nil)
	if err != nil {
		t.Fatalf("decrypt push body: %v", err)
	}
	if end := strings.LastIndexByte(string(record), 2); end >= 0 {
		record = record[:end]
	}
	return record
}

type Received struct {
	Header  http.Header
	Payload push.Payload
}

// Service answers pushes with a fixed status and records what arrived.
type Service struct {
	*httptest.Server
	mu  sync.Mutex
	got []Received
}

// NewService starts a push service for dev that answers with code.
func NewService(t testing.TB, dev Device, code int) *Service {
	t.Helper()
	s := &Service{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload push.Payload
		if err := json.Unmarshal(dev.Decrypt(t, body), &payload); err != nil {
			t.Errorf("payload: %v", err)
		}
		s.mu.Lock()
		s.got = append(s.got, Received{Header: r.Header.Clone(), Payload: payload})
		s.mu.Unlock()
		w.WriteHeader(code)
	}))
	t.Cleanup(s.Close)
	return s
}

// Endpoint is a fresh subscription address on this service.
func (s *Service) Endpoint() string { return s.URL + "/push/" + rand.Text() }

func (s *Service) Requests() []Received {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Received(nil), s.got...)
}
