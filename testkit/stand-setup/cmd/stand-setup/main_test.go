package main

import (
	"context"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunArgumentErrors(t *testing.T) {
	dir := t.TempDir()
	mn := filepath.Join(dir, "mn")
	_ = os.WriteFile(mn, []byte("one two"), 0o600)
	inRepo := filepath.Join(dir, "repo")
	_ = os.MkdirAll(filepath.Join(inRepo, ".git"), 0o750)
	full := func(extra ...string) []string {
		return append([]string{"-base-url", "http://127.0.0.1:1", "-mnemonic-file", mn,
			"-keys-file", filepath.Join(dir, "keys.json"), "-webhook-url", "https://h"}, extra...)
	}
	cases := map[string]struct {
		args []string
		want string
	}{
		"bad flag":     {[]string{"-nope"}, "flag provided"},
		"missing":      {[]string{"-base-url", "x"}, "is required"},
		"keys in repo": {append(full(), "-keys-file", filepath.Join(inRepo, "k.json")), "outside a git repository"},
		"no mnemonic":  {append(full(), "-mnemonic-file", filepath.Join(dir, "none")), "read mnemonic file"},
		"short phrase": {full(), "mnemonic must have"},
	}
	for name, tc := range cases {
		err := run(tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v", name, err)
		}
	}
}

func TestRunValidatesConfig(t *testing.T) {
	dir := t.TempDir()
	mn := filepath.Join(dir, "mn")
	_ = os.WriteFile(mn, []byte(strings.Repeat("w ", 12)), 0o600)
	err := run([]string{"-base-url", "http://127.0.0.1:1", "-mnemonic-file", mn,
		"-keys-file", filepath.Join(dir, "k.json"), "-webhook-url", "https://h", "-tolerance-bps", "900"})
	if err == nil || !strings.Contains(err.Error(), "tolerance") {
		t.Fatalf("err %v", err)
	}
}

func TestHTTPClientCAAndResolve(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	// httptest certificates are valid for example.com and 127.0.0.1.
	u := "https://example.com:" + port

	plain, err := httpClient("", "example.com=127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	get := func(c *http.Client) error {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		resp, err := c.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	if err := get(plain); err == nil {
		t.Fatal("a certificate of an unknown CA must be rejected without -ca-file")
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(ca, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := httpClient(ca, "example.com=127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := get(c); err != nil {
		t.Fatal(err)
	}

	bad := filepath.Join(t.TempDir(), "bad.pem")
	_ = os.WriteFile(bad, []byte("nope"), 0o600)
	for name, args := range map[string][2]string{"no file": {"/nonexistent", ""}, "not pem": {bad, ""}, "resolve": {"", "x"}, "resolve ip": {"", "h=zz"}} {
		if _, err := httpClient(args[0], args[1]); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
