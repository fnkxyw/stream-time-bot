package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnerSetup(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok":true,"result":[
  {"update_id":1,"message":{"from":{"id":7},"chat":{"type":"group","id":-10},"text":"/start 1234567890"}},
  {"update_id":2,"message":{"from":{"id":8},"chat":{"type":"private","id":8},"text":"/start 1111111111"}},
  {"update_id":3,"message":{"from":{"id":10,"is_bot":true},"chat":{"type":"private","id":10},"text":"/start 1234567890"}},
  {"update_id":4,"message":{"from":{"id":9},"chat":{"type":"private","id":9},"text":"/start 1234567890"}}]}`)
	})
	api := telegram{&http.Client{Transport: stubTransport{handler}}, "https://telegram.invalid/"}
	owner, err := waitForOwner(context.Background(), api, "1234567890")
	if err != nil || owner != 9 {
		t.Fatal(owner, err)
	}
	path := filepath.Join(t.TempDir(), "bot-config.json")
	c := credentials{Token: "123:dummy", Admin: owner}
	if err = saveNew(path, c); err != nil {
		t.Fatal(err)
	}
	if err = saveNew(path, credentials{Token: "123:other", Admin: 7}); err == nil {
		t.Fatal("overwrote credentials")
	}
	got, err := saved(path)
	if err != nil || got != c {
		t.Fatal("cannot read credentials")
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("credentials file permissions")
	}
}

func TestConnectByAdmin(t *testing.T) {
	s := fixture(t)
	s.b.group = 0
	s.ask(2, "/start")
	s.ask(1, "/rate 2 600")
	if r := s.submit(2, -123, 0, "/connect@StreamBot"); r.text != "" {
		t.Fatal("member bound group")
	}
	if r := s.submit(2, -123, 0, "/add@StreamBot 01:00-02:00 ру"); r.text != "" {
		t.Fatal("unapproved group")
	}
	s.submit(1, -123, 0, "/connect@StreamBot", "Группа подключена")
	s.submit(2, -123, 0, "/add@StreamBot 01:00-02:00 ру", "60 мин")
	s.ask(1, "/disconnect", "отключён")
	if r := s.submit(2, -123, 0, "02:00-03:00 ру"); r.text != "" {
		t.Fatal("disconnected group")
	}
	s.ask(1, "/stats", "600,00")
}

func TestGuideExample(t *testing.T) {
	s := fixture(t)
	s.ask(2, "/start")
	s.ask(1, "/rate 2 600 01.12.2026", "600,00")
	s.ask(1, "/rate 2 900 еу 01.12.2026", "900,00")
	s.ask(2, "14.12.2026 23:50-00:55 еу", "65 мин")
	s.ask(2, "15.12.2026 01:00-01:30 ру", "30 мин")
	s.ask(1, "/stats 14.12.2026 15.12.2026", "95 мин", "1275,00")
	s.ask(1, "/stats 14.12.2026", "150,00")
	s.ask(1, "/stats 15.12.2026", "1125,00")
}
