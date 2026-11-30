package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
)

func TestDeployUSDTArgumentErrors(t *testing.T) {
	pk, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	testKey := common.Bytes2Hex(crypto.FromECDSA(pk))
	dir := t.TempDir()
	kf := filepath.Join(dir, "deployer")
	_ = os.WriteFile(kf, []byte(testKey+"\n"), 0o600)
	bad := filepath.Join(dir, "bad")
	_ = os.WriteFile(bad, []byte("nope\n"), 0o600)
	inRepo := filepath.Join(dir, "repo")
	_ = os.MkdirAll(filepath.Join(inRepo, ".git"), 0o750)
	repoKey := filepath.Join(inRepo, "k")
	_ = os.WriteFile(repoKey, []byte(testKey), 0o600)
	base := []string{"deploy-usdt", "-rpc-url", "http://127.0.0.1:1", "-deployer-key-file", kf}
	with := func(extra ...string) []string { return append(append([]string{}, base...), extra...) }
	cases := map[string]struct {
		args []string
		want string
	}{
		"bad flag":       {[]string{"deploy-usdt", "-nope"}, "flag provided"},
		"missing":        {[]string{"deploy-usdt"}, "are required"},
		"bad eth":        {with("-eth", "-1"), "-eth"},
		"bad amount":     {with("-amount", "x"), "-amount"},
		"zero amount":    {with("-amount", "0"), "-amount"},
		"bad recipient":  {with("-recipients", "0x12"), "not an address"},
		"deployer repo":  {[]string{"deploy-usdt", "-rpc-url", "x", "-deployer-key-file", repoKey}, "outside a git repository"},
		"payer in repo":  {with("-payer-keys-file", repoKey), "outside a git repository"},
		"no deployer":    {[]string{"deploy-usdt", "-rpc-url", "x", "-deployer-key-file", filepath.Join(dir, "none")}, "read key file"},
		"bad deployer":   {[]string{"deploy-usdt", "-rpc-url", "x", "-deployer-key-file", bad}, "not a private key"},
		"bad payer keys": {with("-payer-keys-file", bad), "not a private key"},
		"bad rpc url":    {[]string{"deploy-usdt", "-rpc-url", "ftp://x", "-deployer-key-file", kf}, "dial anvil"},
		"unreachable":    {with(), "chain id"},
	}
	for name, tc := range cases {
		err := run(tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v", name, err)
		}
	}
}

func TestDedupe(t *testing.T) {
	a := common.HexToAddress("0x00000000000000000000000000000000000000a1")
	b := common.HexToAddress("0x00000000000000000000000000000000000000b2")
	got := dedupe([]common.Address{a, b, a})
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("got %v", got)
	}
}

func TestFundETH(t *testing.T) {
	var got [][]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params []any           `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "anvil_setBalance" {
			got = append(got, req.Params)
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":null}`, req.ID)
	}))
	defer srv.Close()
	rc, err := rpc.Dial(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	a := common.HexToAddress("0x00000000000000000000000000000000000000a1")
	if err := fundETH(context.Background(), rc, []common.Address{a}, big.NewInt(2)); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0][1] != "0x1bc16d674ec80000" { // 2 ETH
		t.Fatalf("got %v", got)
	}
}
