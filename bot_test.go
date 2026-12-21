package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var moscow = time.FixedZone("MSK", 3*3600)
var now = time.Date(2026, 12, 21, 12, 0, 0, 0, moscow)

func TestExamples(t *testing.T) {
	for _, c := range []struct {
		body    string
		minutes int64
		r       string
	}{
		{"00:45-02:05\nеу", 80, "EU"},
		{"23:50-00:55 еу", 65, "EU"},
		{"1:00-2:29 еу", 89, "EU"},
		{"2:00-3:06 еу", 66, "EU"},
		{"00.00-01.10\n01.20-02.40\nЕу", 150, "EU"},
		{"00:00-1:10 ру\n1:20-2:55 ру", 165, "RU"},
		{"2026-12-19 9:05 — 10:35 RU", 90, "RU"},
	} {
		got, err := parseSpans(c.body, now)
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		for _, s := range got {
			n += s.minutes()
			if s.region != c.r {
				t.Fatal(s)
			}
		}
		if n != c.minutes {
			t.Fatal(c.body, n)
		}
	}
	for _, v := range []string{"00:10-00:10 ру", "0:60-1:20 ру", "10:00-11:00", "10:00-11:00 us", "21.12.2026 10:00-14:00 ру", "10:00-11:00 ру\n10:30-11:30 еу", "11:00-11:10 ру\nошибка"} {
		if _, err := parseSpans(v, now); err == nil {
			t.Fatal(v)
		}
	}
}

type session struct {
	t   *testing.T
	b   bot
	seq int64
}

func fixture(t *testing.T) *session {
	db, err := openDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &session{t: t, b: bot{db, 1, -777, moscow, "₽", "StreamBot"}}
}
func (s *session) ask(id int64, body string, wants ...string) response {
	s.t.Helper()
	return s.submit(id, id, 0, body, wants...)
}
func (s *session) submit(id, chatID, edit int64, body string, wants ...string) response {
	s.t.Helper()
	s.seq++
	m := &message{ID: s.seq, Date: now.Unix(), Text: body, From: user{ID: id, First: fmt.Sprintf("User%d", id)}, Chat: chat{ID: chatID, Type: "private"}}
	if chatID < 0 {
		m.Chat.Type = "supergroup"
	}
	u := update{ID: s.seq, Message: m}
	if edit != 0 {
		m.ID = edit
		u.Edited = m
		u.Message = nil
	}
	r, err := s.b.process(u)
	if err != nil {
		s.t.Fatal(body, err)
	}
	for _, w := range wants {
		if !strings.Contains(r.text, w) {
			s.t.Fatalf("%s: want %q, got %q", body, w, r.text)
		}
	}
	return r
}

func TestOvernightPayAndExport(t *testing.T) {
	s := fixture(t)
	s.ask(2, "/start", "Заявка")
	s.ask(1, "/team", "User2")
	s.ask(1, "/rate 2 600 01.12.2026", "600,00")
	s.ask(1, "/rate 2 900 еу 21.12.2026", "900,00")
	s.ask(2, "23:50-00:55 еу", "65 мин", "20.12", "21.12")
	s.ask(2, "01:00-01:30 ру", "30 мин")
	s.ask(1, "/stats вчера", "10 мин", "100,00")
	s.ask(1, "/stats сегодня", "85 мин", "1125,00")
	s.ask(2, "/mine", "95 мин", "1225,00")
	s.ask(2, "/rates", "600,00", "900,00")
	s.ask(1, "/entries 2 вчера", "65 мин")
	r := s.ask(1, "/export 20.12.2026 21.12.2026", "1225,00")
	if !strings.Contains(string(r.file), "2;User2;30;65;95;0;1225,00") {
		t.Fatal(string(r.file))
	}
}
func TestAccessEditsAndReplay(t *testing.T) {
	s := fixture(t)
	s.ask(2, "/start")
	s.ask(3, "/start")
	s.ask(1, "/rate 2 600")
	s.ask(1, "/allow 3")
	s.ask(3, "/stats", "только свои")
	s.ask(3, "/rates 2", "только свои")
	s.ask(3, "/rate 2 1", "только свои")
	if x := s.submit(1, -777, 0, "/export"); x.text != "" || len(x.file) > 0 {
		t.Fatal(x)
	}
	if x := s.submit(2, -778, 0, "1:00-2:00 ру"); x.text != "" {
		t.Fatal(x)
	}
	x := s.submit(2, -777, 0, "1:00-2:00 ру", "№1")
	if strings.Contains(x.text, "₽") {
		t.Fatal("data leak")
	}
	orig := s.seq
	s.seq--
	if r := s.submit(2, -777, 0, "1:00-2:00 ру"); r.text != "" {
		t.Fatal(r)
	}
	s.ask(3, "/delete 1", "не найдена")
	s.ask(2, "1:30-2:30 еу\n3:00-4:00 ру", "Пересечение")
	s.ask(2, "2:00-2:30 еу", "№2")
	s.submit(2, -777, orig, "1:30-2:15 ру", "Пересечение")
	s.ask(2, "/mine", "900,00")
	s.submit(2, -777, orig, "1:30-2:00 ру", "Обновлено")
	s.ask(2, "/mine", "600,00")
	s.ask(2, "/delete 2", "отменена")
	s.ask(1, "/stats", "300,00")
	s.ask(1, "/block 2")
	s.ask(2, "3:00-4:00 ру", "Заявка")
	s.ask(1, "/stats", "300,00")
}

func TestCloseAndMissingRate(t *testing.T) {
	s := fixture(t)
	s.ask(2, "/start")
	s.ask(1, "/allow 2")
	s.ask(2, "20.12.2026 1:00-1:30 ру", "№1")
	msg := s.seq
	s.ask(1, "/stats", "Без ставки 30 мин")
	s.ask(1, "/close 20.12.2026 да", "Период открыт")
	s.ask(1, "/rate 2 500,01 ру 20.12.2026")
	s.ask(1, "/stats", "250,01")
	s.ask(1, "/close 20.12.2026", "подтверждения")
	s.ask(1, "/close 20.12.2026 да", "Закрыто")
	s.ask(2, "/delete 1", "закрыт")
	s.submit(2, 2, msg, "1:00-2:00 ру", "закрыт")
	s.ask(2, "20.12.2026 2:00-3:00 ру", "закрыт")
	s.ask(1, "/rate 2 100 01.12.2026", "закрыт")
	s.ask(1, "/rate 2 100", "100,00")
	s.ask(1, "/stats", "250,01")
}

func TestRoundOnceAndTeamTotal(t *testing.T) {
	s := fixture(t)
	s.ask(2, "/start")
	s.ask(3, "/start")
	s.ask(1, "/rate 2 100")
	s.ask(1, "/rate 3 600")
	s.ask(2, "1:00-1:01 ру\n1:02-1:03 еу")
	s.ask(3, "1:00-1:10 еу")
	s.ask(1, "/stats", "3,33", "100,00", "103,33")
	s.ask(2, "/mine", "3,33")
	if safeCell("=2+2") != "'=2+2" {
		t.Fatal("unsafe CSV")
	}
	for _, v := range []string{"0", "-1", "1.000", "NaN", "100000000"} {
		if _, ok := amount(v); ok {
			t.Fatal(v)
		}
	}
}

type stubTransport struct{ http.Handler }

func (s stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	return w.Result(), nil
}

func TestTelegramWire(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/getUpdates":
			fmt.Fprint(w, `{"ok":true,"result":[{"update_id":42,"message":{"message_id":7,"from":{"id":2,"first_name":"Тимур"},"chat":{"type":"private","id":2},"date":1797843600,"text":"/start"}}]}`)
			return
		case "/sendMessage":
			var payload struct{ Text string }
			if json.NewDecoder(r.Body).Decode(&payload) != nil || !strings.Contains(payload.Text, "Тимур") {
				t.Error("wrong message")
			}
		case "/sendDocument":
			file, h, err := r.FormFile("document")
			if err != nil {
				t.Error(err)
				return
			}
			defer file.Close()
			if h.Filename != "streams.csv" || r.FormValue("chat_id") != "1" {
				t.Error("bad export")
			}
		default:
			t.Error("unknown request")
		}
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	})
	api := telegram{&http.Client{Transport: stubTransport{handler}}, "https://telegram.invalid/"}
	ctx := context.Background()
	var updates []update
	if err := api.call(ctx, "getUpdates", nil, nil, &updates); err != nil || len(updates) != 1 {
		t.Fatal(err)
	}
	reply, err := fixture(t).b.process(updates[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = api.send(ctx, 2, reply); err != nil {
		t.Fatal(err)
	}
	if err = api.send(ctx, 1, response{"Ведомость", []byte("table")}); err != nil {
		t.Fatal(err)
	}
}

func TestSetupAndGroup(t *testing.T) {
	s := fixture(t)
	s.submit(1, -888, 0, "/groupid@StreamBot", "GROUP_ID=-888")
	if r := s.submit(2, -888, 0, "/groupid@StreamBot"); r.text != "" {
		t.Fatal(r)
	}
	s.b.admin = 0
	s.ask(2, "/id", "ADMIN_ID")
	s.ask(2, "/stats", "ADMIN_ID")
}

func TestMonthBoundary(t *testing.T) {
	s := fixture(t)
	s.ask(2, "/start")
	s.ask(1, "/rate 2 600 01.11.2026")
	s.ask(2, "30.11.2026 23:50-00:55 еу", "65 мин")
	s.ask(1, "/stats прошлый", "10 мин", "100,00")
	s.ask(1, "/stats", "55 мин", "550,00")
	s.ask(1, "/stats 30.11.2026 01.12.2026", "650,00")
	s.ask(1, "/stats 01.12.2026 30.11.2026", "раньше")
}
