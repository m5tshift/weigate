package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMock(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /control/endpoints/known":
			_, _ = w.Write([]byte(`{"name":"known","secretVersion":3}`))
		case "GET /control/endpoints/nosecret":
			_, _ = w.Write([]byte(`{"name":"nosecret"}`))
		case "PUT /control/endpoints/known/secret":
			b, _ := io.ReadAll(r.Body)
			got = string(b)
		case "PUT /control/endpoints/bad/secret":
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	m := NewMock(srv.URL+"/", nil)
	ctx := context.Background()
	for ep, want := range map[string]int{"known": 3, "nosecret": 0, "unknown": 0} {
		if v, err := m.SecretVersion(ctx, ep); err != nil || v != want {
			t.Errorf("%s: %d, %v", ep, v, err)
		}
	}
	if err := m.SetSecret(ctx, "known", 4, "s3cret"); err != nil || got != `{"secret":"s3cret","version":4}` {
		t.Errorf("set: %v, body %s", err, got)
	}
	err := m.SetSecret(ctx, "bad", 1, "s3cret")
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error must exist and not hold the secret: %v", err)
	}
}
