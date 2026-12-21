package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type credentials struct {
	Token string
	Admin int64
}

var tokenFormat = regexp.MustCompile("^[0-9]+:[a-zA-Z0-9_-]+$")

func api(token string) telegram {
	return telegram{&http.Client{Timeout: 55 * time.Second}, "https://api.telegram.org/bot" + token + "/"}
}
func configPath() string {
	return filepath.Join(filepath.Dir(config("DB_PATH", "streams.db")), "bot-config.json")
}
func saved(path string) (credentials, error) {
	var c credentials
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if json.Unmarshal(data, &c) != nil || c.Admin <= 0 || !tokenFormat.MatchString(c.Token) {
		return credentials{}, errors.New("не удалось прочитать настройки бота")
	}
	return c, nil
}
func saveNew(path string, c credentials) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".setup-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(c)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// Atomic creation. Two launchers cannot overwrite each other's owner.
	return os.Link(f.Name(), path)
}

func enterToken() (string, error) {
	fmt.Println("Вставьте токен от @BotFather и нажмите Enter. Ввод скрыт.")
	echo := func(mode string) error {
		cmd := exec.Command("stty", mode)
		cmd.Stdin = os.Stdin
		return cmd.Run()
	}
	if err := echo("-echo"); err != nil {
		return "", errors.New("не удалось скрыть ввод. Запустите мастер в интерактивном окне")
	}
	defer echo("echo")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Println()
	token := strings.TrimSpace(line)
	if err != nil || !tokenFormat.MatchString(token) {
		return "", errors.New("токен не распознан. Скопируйте всю строку с двоеточием из @BotFather")
	}
	return token, nil
}

// Only the account that supplies the locally displayed code in a private chat can claim the bot.
func waitForOwner(ctx context.Context, t telegram, code string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var offset int64
	for {
		var updates []update
		err := t.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 20, "allowed_updates": []string{"message", "edited_message"}}, nil, &updates)
		if ctx.Err() != nil {
			return 0, errors.New("время ожидания истекло. Откройте файл запуска снова")
		}
		if err != nil {
			return 0, err
		}
		for _, u := range updates {
			offset = u.ID + 1
			m := u.Message
			if m != nil && !m.From.Bot && m.From.ID > 0 && m.Chat.Type == "private" && m.Chat.ID == m.From.ID && strings.TrimSpace(m.Text) == "/start "+code {
				return m.From.ID, nil
			}
		}
	}
}

func setup(ctx context.Context, out io.Writer) error {
	path := configPath()
	if config("BOT_TOKEN", "") != "" {
		fmt.Fprintln(out, "Использую настройки из переменных окружения.")
		return nil
	}
	if c, err := saved(path); err == nil {
		var me user
		if err = api(c.Token).call(ctx, "getMe", map[string]string{}, nil, &me); err != nil {
			return err
		}
		fmt.Fprintf(out, "Настройки уже сохранены. Бот @%s.\n", me.Username)
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	token, err := enterToken()
	if err != nil {
		return err
	}
	t := api(token)
	var me user
	if err = t.call(ctx, "getMe", map[string]string{}, nil, &me); err != nil {
		return err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(10000000000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%010d", n.Int64())
	fmt.Fprintf(out, "Откройте в Telegram @%s и отправьте ему в личку в течение 5 минут команду целиком\n\n/start %s\n\nКод только для вас. Никому его не пересылайте.\n", me.Username, code)
	id, err := waitForOwner(ctx, t, code)
	if err != nil {
		return err
	}
	if err = saveNew(path, credentials{Token: token, Admin: id}); err != nil {
		return err
	}
	fmt.Fprintln(out, "Владелец подтверждён. Настройки сохранены.")
	return nil
}
