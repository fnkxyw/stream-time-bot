package main

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type user struct {
	ID       int64
	First    string `json:"first_name"`
	Last     string `json:"last_name"`
	Username string
	Bot      bool `json:"is_bot"`
}

func (u user) label() string {
	s := strings.Join(strings.Fields(u.First+" "+u.Last), " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, s)
	if u.Username != "" {
		s += " @" + u.Username
	}
	if strings.TrimSpace(s) == "" {
		return number(u.ID)
	}
	return strings.TrimSpace(s)
}

type chat struct {
	ID   int64
	Type string
}
type message struct {
	ID         int64 `json:"message_id"`
	Date       int64
	From       user
	Chat       chat
	Text       string
	SenderChat *chat `json:"sender_chat"`
}
type update struct {
	ID      int64 `json:"update_id"`
	Message *message
	Edited  *message `json:"edited_message"`
}
type bot struct {
	db                 *sql.DB
	admin, group       int64
	loc                *time.Location
	currency, username string
}

const help = `Отправь время начала, конца и регион.
23:50-00:55 еу
Можно несколько интервалов сразу
00.00-01.10
01.20-02.40
ру

Без даты беру последний завершённый интервал. Дату начала можно написать перед временем, например 20.12.2026 23:50-00:55 ру.

 /mine — мои минуты и зарплата
 /log — мои записи
 /rates — мои ставки
 /delete 42 — отменить запись №42
 /id — мой Telegram ID

По умолчанию показываю текущий месяц. После команды можно написать «вчера», «прошлый», одну дату или две, например
/mine 01.12.2026 15.12.2026`

const adminHelp = `

Управление командой
/team — участники и заявки
/allow 123 — разрешить записи
/block 123 — запретить новые записи
/rate 123 600 — ставка в час с сегодняшнего дня, РУ и ЕУ
/rate 123 750 еу 01.12.2026 — задать ставку ЕУ с даты
/rates 123 — история ставок
/entries 123 — записи стримера
/stats — сводка выплат
/export — ведомость CSV
/close — закрытие периода
/connect@ИмяБота — отправить в нужной группе
/disconnect — отключить группу из лички

К /entries, /stats и /export можно добавить период.`

func (b bot) process(u update) (response, error) {
	m := u.Message
	edited := u.Edited != nil
	if edited {
		m = u.Edited
	}
	if m == nil || m.From.ID <= 0 || m.From.Bot || m.SenderChat != nil || strings.TrimSpace(m.Text) == "" {
		return response{}, nil
	}
	private := m.Chat.Type == "private" && m.Chat.ID == m.From.ID
	if !private && !edited && m.From.ID == b.admin && m.Chat.ID < 0 &&
		strings.EqualFold(strings.TrimSpace(m.Text), "/groupid@"+b.username) {
		return say("GROUP_ID=%d", m.Chat.ID), nil
	}
	connect := !private && m.Chat.ID < 0 && strings.EqualFold(strings.TrimSpace(m.Text), "/connect@"+b.username)
	disconnect := private && strings.EqualFold(strings.TrimSpace(m.Text), "/disconnect")
	if (connect || disconnect) && !edited && m.From.ID == b.admin {
		if b.group != 0 {
			return say("Группа задана вручную через GROUP_ID."), nil
		}
		id := m.Chat.ID
		if disconnect {
			id = 0
		}
		_, err := b.db.Exec("INSERT OR REPLACE INTO settings(key,value) VALUES('group_id',?)", id)
		if disconnect {
			return say("Приём из группы отключён. История сохранена."), err
		}
		return say("Группа подключена. Стримерам нужно получить доступ через /start в личке. Пример записи в группе\n/add@%s 23:50-00:55 еу", b.username), err
	}
	if !private {
		group := b.group
		if group == 0 {
			err := b.db.QueryRow("SELECT coalesce((SELECT value FROM settings WHERE key='group_id'),0)").Scan(&group)
			if err != nil {
				return response{}, err
			}
		}
		if group == 0 || group != m.Chat.ID {
			return response{}, nil
		}
	}
	if b.admin == 0 {
		if private {
			return say("Твой Telegram ID — %d. Для запуска укажи ADMIN_ID в настройках бота.", m.From.ID), nil
		}
		return response{}, nil
	}
	tx, err := b.db.Begin()
	if err != nil {
		return response{}, err
	}
	defer tx.Rollback()
	result, err := tx.Exec("INSERT OR IGNORE INTO processed(update_id,sent) VALUES(?,?)", u.ID, m.Date)
	if err != nil {
		return response{}, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return response{}, err
	}
	q := request{Tx: tx, m: *m, now: time.Unix(m.Date, 0).In(b.loc), admin: private && m.From.ID == b.admin, currency: b.currency}
	err = tx.QueryRow("SELECT coalesce((SELECT value FROM settings WHERE key='closed'),0)").Scan(&q.closed)
	if err != nil {
		return response{}, err
	}
	reply, err := q.route(b, private, edited)
	if err != nil {
		return response{}, err
	}
	return reply, tx.Commit()
}

func (q request) route(b bot, private, edited bool) (response, error) {
	body := strings.TrimSpace(q.m.Text)
	fields := strings.Fields(body)
	cmd, target, _ := strings.Cut(strings.ToLower(fields[0]), "@")
	if target != "" && !strings.EqualFold(target, b.username) {
		return response{}, nil
	}
	args := fields[1:]
	if edited && strings.HasPrefix(cmd, "/") && cmd != "/add" {
		return response{}, nil
	}
	if !private && cmd != "/add" && !looksLikeTime.MatchString(body) {
		return response{}, nil
	}
	if cmd == "/id" {
		return say("Твой Telegram ID — %d", q.m.From.ID), nil
	}
	if !private {
		var enabled bool
		err := q.QueryRow("SELECT EXISTS(SELECT 1 FROM people WHERE id=? AND enabled=1)", q.m.From.ID).Scan(&enabled)
		if err != nil || !enabled {
			return response{}, err
		}
	} else {
		enabled, err := q.remember()
		if err != nil {
			return response{}, err
		}
		if !q.admin && !enabled {
			return say("Заявка на доступ · %s\nТвой ID — %d. Передай его администратору. После подключения отправь /start.", q.m.From.label(), q.m.From.ID), nil
		}
	}
	if cmd == "/add" {
		body = strings.TrimSpace(body[len(fields[0]):])
	}
	if cmd == "/add" || !strings.HasPrefix(cmd, "/") {
		return q.record(body, edited)
	}
	if !private {
		return response{}, nil
	}
	switch cmd {
	case "/start", "/help":
		s := help
		if q.admin {
			s += adminHelp
		}
		return say("Часовой пояс — %s\n%s", b.loc, s), nil
	case "/mine", "/log":
		p, err := period(args, q.now)
		if err != nil {
			return say("%s", err), nil
		}
		if cmd == "/log" {
			return q.history(q.m.From.ID, p)
		}
		return q.report(q.m.From.ID, p, false)
	case "/delete":
		if len(args) != 1 {
			return say("Например, /delete 42"), nil
		}
		id, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || id < 1 {
			return say("Например, /delete 42"), nil
		}
		return q.remove(id)
	case "/rates":
		if len(args) == 0 {
			return q.rates(q.m.From.ID)
		}
	}
	if !q.admin {
		return say("Доступны только свои данные. Команды — /help."), nil
	}
	switch cmd {
	case "/team":
		return q.team()
	case "/stats", "/export":
		p, err := period(args, q.now)
		if err != nil {
			return say("%s", err), nil
		}
		return q.report(0, p, cmd == "/export")
	case "/close":
		return q.closePeriod(args)
	case "/allow", "/block", "/rate", "/rates", "/entries":
		if len(args) == 0 {
			if cmd == "/rate" {
				return say(rateHelp), nil
			}
			return say("Укажи Telegram ID из /team."), nil
		}
		id, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || id < 1 {
			return say("Нужен числовой Telegram ID из /team."), nil
		}
		var name string
		err = q.QueryRow("SELECT name FROM people WHERE id=?", id).Scan(&name)
		if err == sql.ErrNoRows {
			return say("Сначала стример должен отправить /start в личку боту."), nil
		}
		if err != nil {
			return response{}, err
		}
		switch cmd {
		case "/rate":
			return q.rate(id, args[1:])
		case "/rates":
			return q.rates(id)
		case "/entries":
			p, err := period(args[1:], q.now)
			if err != nil {
				return say("%s", err), nil
			}
			return q.history(id, p)
		default:
			if len(args) != 1 || id == b.admin {
				return say("Укажи один ID стримера."), nil
			}
			enabled := cmd == "/allow"
			_, err = q.Exec("UPDATE people SET enabled=? WHERE id=?", enabled, id)
			if enabled {
				return say("%s · доступ открыт.", name), err
			}
			return say("%s · доступ отключён. История сохранена.", name), err
		}
	}
	return say("Команда не найдена. Список — /help."), nil
}

func (q request) team() (response, error) {
	rows, err := q.Query("SELECT id,name,enabled FROM people WHERE id<>? ORDER BY enabled,name", q.m.From.ID)
	if err != nil {
		return response{}, err
	}
	defer rows.Close()
	var s strings.Builder
	for rows.Next() {
		var id int64
		var name string
		var enabled bool
		if err = rows.Scan(&id, &name, &enabled); err != nil {
			return response{}, err
		}
		state := "нет доступа"
		if enabled {
			state = "активен"
		}
		fmt.Fprintf(&s, "%s · %d · %s\n", name, id, state)
	}
	if s.Len() == 0 {
		return say("Попроси стримеров отправить /start в личку боту."), rows.Err()
	}
	return say("%s\nНазначить ставку и открыть доступ\n/rate ID 600", s.String()), rows.Err()
}

func (q request) closePeriod(args []string) (response, error) {
	if len(args) == 0 {
		status := "Закрытых периодов нет."
		if q.closed > 0 {
			status = fmt.Sprintf("Закрыто по %s.", q.local(q.closed).AddDate(0, 0, -1).Format(dateLayout))
		}
		return say("%s\nПример команды для закрытия всех дней по указанную дату включительно\n/close 30.11.2026", status), nil
	}
	d, err := date(args[0], q.now.Location())
	if err != nil {
		return say("%s", err), nil
	}
	end := d.AddDate(0, 0, 1)
	if end.Unix() <= q.closed {
		return q.locked(), nil
	}
	if end.After(day(q.now)) {
		return say("Закрывать можно только завершённые дни."), nil
	}
	if len(args) != 2 || args[1] != "да" {
		return say("Записи и ставки по %s включительно больше нельзя будет изменить через бота. Сначала сохрани /export за нужный период. Для подтверждения отправь\n/close %s да", args[0], args[0]), nil
	}
	people, err := q.calculate(0, span{start: q.local(q.closed), end: end})
	if err != nil {
		return response{}, err
	}
	for _, e := range people {
		if e.missing > 0 {
			return say("Период открыт. У %s (ID %d) без ставки %d мин.", e.name, e.id, e.missing), nil
		}
	}
	_, err = q.Exec("INSERT OR REPLACE INTO settings(key,value) VALUES('closed',?)", end.Unix())
	return say("Закрыто по %s включительно.", args[0]), err
}
