package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ark/master/app/config"
)

func TestPostgresDSN(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.DB
		wantHost string
		wantUser string
		wantPass string
		wantPath string
	}{
		{
			name:     "simple",
			cfg:      config.DB{DB: "master", Host: "localhost:5432", Username: "user", Password: "pass"},
			wantHost: "localhost:5432",
			wantUser: "user",
			wantPass: "pass",
			wantPath: "/master",
		},
		{
			name:     "special characters in password",
			cfg:      config.DB{DB: "master", Host: "db.local", Username: "user", Password: "p@ss:word/?#"},
			wantHost: "db.local",
			wantUser: "user",
			wantPass: "p@ss:word/?#",
			wantPath: "/master",
		},
		{
			name:     "empty database name",
			cfg:      config.DB{Host: "localhost", Username: "u", Password: "p"},
			wantHost: "localhost",
			wantUser: "u",
			wantPass: "p",
			wantPath: "/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := url.Parse(postgresDSN(tt.cfg))
			if err != nil {
				t.Fatalf("url.Parse: %v", err)
			}
			if u.Scheme != "postgres" {
				t.Fatalf("Scheme = %q, want postgres", u.Scheme)
			}
			if u.Host != tt.wantHost || u.Path != tt.wantPath {
				t.Fatalf("Host/Path = %q/%q, want %q/%q", u.Host, u.Path, tt.wantHost, tt.wantPath)
			}
			if u.User.Username() != tt.wantUser {
				t.Fatalf("Username = %q, want %q", u.User.Username(), tt.wantUser)
			}
			pass, _ := u.User.Password()
			if pass != tt.wantPass {
				t.Fatalf("Password = %q, want %q", pass, tt.wantPass)
			}
			if u.Query().Get("sslmode") != "disable" {
				t.Fatalf("sslmode = %q, want disable", u.Query().Get("sslmode"))
			}
		})
	}
}

func TestLoadTLSConfig(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		cfg, err := loadTLSConfig(config.TLS{})
		if err != nil || cfg != nil {
			t.Fatalf("loadTLSConfig(disabled) = %v, %v; want nil, nil", cfg, err)
		}
	})

	certFile, keyFile := writeSelfSignedCert(t)
	t.Run("enabled", func(t *testing.T) {
		cfg, err := loadTLSConfig(config.TLS{Enabled: true, CertFile: certFile, KeyFile: keyFile})
		if err != nil {
			t.Fatalf("loadTLSConfig: %v", err)
		}
		if cfg == nil || cfg.MinVersion != tls.VersionTLS12 || len(cfg.Certificates) != 1 {
			t.Fatalf("unexpected tls config: %+v", cfg)
		}
	})

	t.Run("missing files", func(t *testing.T) {
		_, err := loadTLSConfig(config.TLS{
			Enabled:  true,
			CertFile: filepath.Join(t.TempDir(), "missing.pem"),
			KeyFile:  filepath.Join(t.TempDir(), "missing.key"),
		})
		if err == nil {
			t.Fatal("loadTLSConfig succeeded, want error")
		}
	})
}

func writeSelfSignedCert(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certFile, keyFile
}

func TestCheckHealth(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		wantErr bool
	}{
		{
			name: "success",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			},
		},
		{
			name: "unexpected status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
			},
			wantErr: true,
		},
		{
			name: "invalid json",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{`))
			},
			wantErr: true,
		},
		{
			name: "wrong status field",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"degraded"}`))
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			err := checkHealth(srv.Client(), srv.URL)
			if tt.wantErr {
				if err == nil {
					t.Fatal("checkHealth succeeded, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("checkHealth: %v", err)
			}
		})
	}
}
