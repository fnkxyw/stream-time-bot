package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"
)

type telegram struct {
	client *http.Client
	base   string
}

func (t telegram) call(ctx context.Context, method string, params any, file []byte, result any) error {
	var body bytes.Buffer
	contentType := "application/json"
	if len(file) > 0 {
		w := multipart.NewWriter(&body)
		contentType = w.FormDataContentType()
		for k, v := range params.(map[string]string) {
			if err := w.WriteField(k, v); err != nil {
				return err
			}
		}
		part, err := w.CreateFormFile("document", "streams.csv")
		if err != nil {
			return err
		}
		if _, err = part.Write(file); err != nil {
			return err
		}
		if err = w.Close(); err != nil {
			return err
		}
	} else if err := json.NewEncoder(&body).Encode(params); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+method, &body)
	if err != nil {
		return errors.New("invalid request")
	}
	req.Header.Set("Content-Type", contentType)
	res, err := t.client.Do(req)
	// URL contains the bot token. Never log transport errors verbatim.
	if err != nil {
		return fmt.Errorf("%s: Telegram недоступен", method)
	}
	defer res.Body.Close()
	var envelope struct {
		OK         bool
		Result     json.RawMessage
		Parameters struct {
			Retry int `json:"retry_after"`
		}
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&envelope); err != nil {
		return fmt.Errorf("%s: некорректный ответ, HTTP %d", method, res.StatusCode)
	}
	if !envelope.OK {
		if wait := envelope.Parameters.Retry; wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(wait) * time.Second):
			}
		}
		return fmt.Errorf("%s: ошибка Telegram, HTTP %d", method, res.StatusCode)
	}
	if result != nil {
		return json.Unmarshal(envelope.Result, result)
	}
	return nil
}

func chunks(s string) []string {
	var parts []string
	rs := []rune(strings.TrimSpace(s))
	for len(rs) > 0 {
		n := min(len(rs), 2000)
		if n < len(rs) {
			for i := n - 1; i >= n/2; i-- {
				if rs[i] == '\n' {
					n = i + 1
					break
				}
			}
		}
		parts = append(parts, string(rs[:n]))
		rs = rs[n:]
	}
	return parts
}

func (t telegram) send(ctx context.Context, id int64, r response) error {
	if len(r.file) > 0 {
		return t.call(ctx, "sendDocument", map[string]string{"chat_id": number(id), "caption": r.text}, r.file, nil)
	}
	for _, part := range chunks(r.text) {
		if err := t.call(ctx, "sendMessage", map[string]any{"chat_id": id, "text": part}, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

func (b bot) poll(ctx context.Context, t telegram) {
	var offset int64
	for ctx.Err() == nil {
		var updates []update
		err := t.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 40, "limit": 50, "allowed_updates": []string{"message", "edited_message"}}, nil, &updates)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Print(err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(4 * time.Second):
			}
			continue
		}
		for _, u := range updates {
			if ctx.Err() != nil {
				return
			}
			r, err := b.process(u)
			if err != nil {
				log.Printf("update %d: %v", u.ID, err)
				r = say("Не удалось обработать сообщение. Проверь /log и повтори запрос.")
			}
			m := u.Message
			if u.Edited != nil {
				m = u.Edited
			}
			if m != nil && (r.text != "" || len(r.file) > 0) {
				if err = t.send(ctx, m.Chat.ID, r); err != nil {
					log.Print(err)
				}
			}
			offset = u.ID + 1
		}
	}
}

func config(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func run() error {
	if len(os.Args) == 2 && os.Args[1] == "setup" {
		return setup(context.Background(), os.Stdout)
	}
	token := config("BOT_TOKEN", "")
	defaultAdmin := "0"
	if token == "" {
		c, err := saved(configPath())
		if os.IsNotExist(err) {
			return errors.New("сначала запустите мастер настройки или задайте BOT_TOKEN")
		}
		if err != nil {
			return err
		}
		token = c.Token
		defaultAdmin = number(c.Admin)
	}
	if token == "" || strings.ContainsAny(token, "/ ?#") {
		return errors.New("укажи BOT_TOKEN")
	}
	admin, err := strconv.ParseInt(config("ADMIN_ID", defaultAdmin), 10, 64)
	if err != nil || admin < 0 {
		return errors.New("ADMIN_ID должен быть положительным числом или 0")
	}
	group, err := strconv.ParseInt(config("GROUP_ID", "0"), 10, 64)
	if err != nil || group > 0 {
		return errors.New("GROUP_ID должен быть отрицательным числом или 0")
	}
	loc, err := time.LoadLocation(config("BOT_TZ", "Europe/Moscow"))
	if err != nil {
		return err
	}
	currency := config("CURRENCY", "₽")
	if len([]rune(currency)) > 10 || strings.ContainsAny(currency, "\r\n;") {
		return errors.New("проверь CURRENCY")
	}
	db, err := openDB(config("DB_PATH", "streams.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	t := api(token)
	var me user
	if err = t.call(ctx, "getMe", map[string]any{}, nil, &me); err != nil {
		return err
	}
	b := bot{db, admin, group, loc, currency, me.Username}
	log.Printf("@%s запущен, %s", me.Username, loc)
	if admin == 0 {
		log.Print("Режим настройки. Отправь /id в личку боту и задай ADMIN_ID.")
	}
	b.poll(ctx, t)
	return nil
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
