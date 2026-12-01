// Command stand-setup registers the merchants of the stand (SRS 8.1) and
// configures them: xpub from a test mnemonic, merchant-mock webhook URL,
// tolerance. It runs from the work machine, there is no image. Re-running is
// safe: merchants already in the keys file are reused.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/m5tshift/weigate/testkit/stand-setup/internal/client"
	"github.com/m5tshift/weigate/testkit/stand-setup/internal/setup"
	"github.com/m5tshift/weigate/testkit/stand-setup/internal/wallet"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "stand-setup:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "deploy-usdt" {
		return runDeployUSDT(args[1:], os.Stdout)
	}
	fs := flag.NewFlagSet("stand-setup", flag.ContinueOnError)
	var (
		baseURL      = fs.String("base-url", "", "merchant-service base URL, e.g. https://weigate.example.com (required)")
		mnemonicFile = fs.String("mnemonic-file", "", "file with the test mnemonic, outside the repository (required)")
		keysFile     = fs.String("keys-file", "", "output file for API keys, outside git (required)")
		webhookURL   = fs.String("webhook-url", "", "webhook URL of merchant-mock (required); \"{name}\" becomes the merchant name, e.g. http://merchant-mock.apps.svc.cluster.local:8080/webhook/{name}")
		mockURL      = fs.String("mock-url", "", "control API of merchant-mock, e.g. http://127.0.0.1:18081 through port-forward; with it the signing secret of every merchant is rotated once and given to the mock")
		caFile       = fs.String("ca-file", "", "PEM file with the CA that signed the gateway certificate; added to the system roots")
		resolve      = fs.String("resolve", "", "host=ip: connect to this host at the given IP instead of DNS, e.g. weigate.home.arpa=192.168.1.210")
		count        = fs.Int("merchants", 60, "regular merchants (profile 8.1)")
		extra        = fs.Int("extra", 1, "additional merchants (acceptance 8.3)")
		tolerance    = fs.Int("tolerance-bps", 100, "tolerance in basis points, 0..500")
		prefix       = fs.String("name-prefix", "stand-merchant", "merchant name prefix")
		domain       = fs.String("email-domain", "stand.example.com", "domain of merchant emails")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}
	for name, v := range map[string]string{"base-url": *baseURL, "mnemonic-file": *mnemonicFile, "keys-file": *keysFile, "webhook-url": *webhookURL} {
		if v == "" {
			return fmt.Errorf("-%s is required", name)
		}
	}
	for _, p := range []string{*mnemonicFile, *keysFile} {
		in, err := setup.InsideGitRepo(p)
		if err != nil {
			return err
		}
		if in {
			return errors.New("secret files must be outside a git repository: " + p)
		}
	}
	raw, err := os.ReadFile(*mnemonicFile)
	if err != nil {
		return fmt.Errorf("read mnemonic file: %w", err)
	}
	w, err := wallet.New(string(raw))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	hc, err := httpClient(*caFile, *resolve)
	if err != nil {
		return err
	}
	cfg := setup.Config{
		Count: *count, Extra: *extra, NamePrefix: *prefix, EmailDomain: *domain,
		WebhookURL: *webhookURL, ToleranceBps: *tolerance, KeysPath: *keysFile,
	}
	if *mockURL != "" {
		cfg.Mock = client.NewMock(*mockURL, hc)
	}
	res, err := setup.Run(ctx, client.New(*baseURL, hc), w, cfg, log)
	log.Info("done", "registered", res.Registered, "reused", res.Reused,
		"configured", res.Configured, "unchanged", res.Unchanged)
	return err
}

// httpClient returns the client for merchant-service and merchant-mock. caFile adds a CA to the system roots
// (the gateway certificate is issued by the stand CA); resolve ("host=ip") replaces DNS for one host.
func httpClient(caFile, resolve string) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	// Below `timeout client`/`timeout server` (60 s) of the HAProxy in front of the gateway.
	tr.IdleConnTimeout = 30 * time.Second
	if caFile != "" {
		pem, err := os.ReadFile(caFile) //nolint:gosec // path is an operator-supplied argument
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("CA file has no PEM certificate")
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	if resolve != "" {
		host, ip, ok := strings.Cut(resolve, "=")
		if !ok || host == "" || net.ParseIP(ip) == nil {
			return nil, errors.New("-resolve must be host=ip")
		}
		d := &net.Dialer{Timeout: 10 * time.Second}
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if h, port, err := net.SplitHostPort(addr); err == nil && strings.EqualFold(h, host) {
				addr = net.JoinHostPort(ip, port)
			}
			return d.DialContext(ctx, network, addr)
		}
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: tr}, nil
}
