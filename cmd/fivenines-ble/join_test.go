package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func fakeHost(t *testing.T, body string, status *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		if c := int(status.Load()); c != 0 && c != 200 {
			w.WriteHeader(c)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func decode(t *testing.T, b []byte) joinInfo {
	t.Helper()
	var j joinInfo
	if err := json.Unmarshal(b, &j); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestRecordUsesHostCode(t *testing.T) {
	var status atomic.Int32
	srv := fakeHost(t, `{"ok":true,"host":true,"incidents":[{"code":"666","players":0,"playing":false}]}`, &status)
	s := newSource(joinInfo{Relay: "ws://192.168.1.1:8765", WiFi: "fn", WPW: "pw"}, srv.URL)
	b, err := s.record(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := decode(t, b)
	want := joinInfo{Code: "666", Relay: "ws://192.168.1.1:8765", WiFi: "fn", WPW: "pw"}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestPinnedCodeSkipsHost(t *testing.T) {
	s := newSource(joinInfo{Code: "INC-1", Relay: "ws://r"}, "http://127.0.0.1:1")
	b, err := s.record(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if decode(t, b).Code != "INC-1" {
		t.Fatalf("got %s", b)
	}
}

func TestHostGoneKeepsLastCode(t *testing.T) {
	var status atomic.Int32
	srv := fakeHost(t, `{"incidents":[{"code":"777"}]}`, &status)
	s := newSource(joinInfo{Relay: "ws://r"}, srv.URL)
	if _, err := s.record(context.Background()); err != nil {
		t.Fatal(err)
	}
	status.Store(500)
	b, err := s.record(context.Background())
	if err != nil {
		t.Fatalf("expected the last code, got %v", err)
	}
	if decode(t, b).Code != "777" {
		t.Fatalf("got %s", b)
	}
}

func TestNoCodeIsAnError(t *testing.T) {
	var status atomic.Int32
	for name, body := range map[string]string{
		"no incidents":  `{"incidents":[]}`,
		"empty code":    `{"incidents":[{"code":""}]}`,
		"not json":      `nope`,
		"wrong payload": `{}`,
	} {
		srv := fakeHost(t, body, &status)
		s := newSource(joinInfo{Relay: "ws://r"}, srv.URL)
		if _, err := s.record(context.Background()); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := newSource(joinInfo{}, "").record(context.Background()); err == nil {
		t.Error("no host, no code: want an error")
	}
}

func TestRecordTooLong(t *testing.T) {
	s := newSource(joinInfo{Code: "INC-1", Relay: "ws://r", WPW: strings.Repeat("x", maxRecord)}, "")
	if _, err := s.record(context.Background()); err == nil {
		t.Fatal("want an error for a record over the GATT limit")
	}
}

func TestPublicHostHasNoCode(t *testing.T) {
	var status atomic.Int32
	srv := fakeHost(t, `{"public":true,"host":true,"incidents":[]}`, &status)
	s := newSource(joinInfo{Relay: "ws://r", WiFi: "fn"}, srv.URL)
	b, err := s.record(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := decode(t, b); got.Code != "" || got.Relay != "ws://r" || got.WiFi != "fn" {
		t.Fatalf("got %s", b)
	}
}
