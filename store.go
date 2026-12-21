package main

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const schema = `
CREATE TABLE IF NOT EXISTS people(
 id INTEGER PRIMARY KEY, name TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS rates(
 person INTEGER NOT NULL REFERENCES people(id), region TEXT NOT NULL CHECK(region IN ('RU','EU')),
 since INTEGER NOT NULL, cents INTEGER NOT NULL CHECK(cents>0), PRIMARY KEY(person,region,since));
CREATE TABLE IF NOT EXISTS streams(
 id INTEGER PRIMARY KEY AUTOINCREMENT, person INTEGER NOT NULL REFERENCES people(id),
 region TEXT NOT NULL CHECK(region IN ('RU','EU')), start INTEGER NOT NULL, finish INTEGER NOT NULL CHECK(finish>start),
 chat INTEGER NOT NULL, msg INTEGER NOT NULL, void INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS by_person ON streams(person,finish,start) WHERE void=0;
CREATE INDEX IF NOT EXISTS by_message ON streams(chat,msg);
CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS processed(update_id INTEGER PRIMARY KEY, sent INTEGER NOT NULL);
`

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", path+"?_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type request struct {
	*sql.Tx
	m        message
	now      time.Time
	closed   int64 // First instant still open for changes
	admin    bool
	currency string
}

type response struct {
	text string
	file []byte
}

func say(format string, args ...any) response { return response{text: fmt.Sprintf(format, args...)} }
func (q request) locked() response {
	return say("Период по %s закрыт. Изменения запрещены.", q.local(q.closed).AddDate(0, 0, -1).Format(dateLayout))
}
func (q request) local(t int64) time.Time { return time.Unix(t, 0).In(q.now.Location()) }
func (q request) remember() (bool, error) {
	u := q.m.From
	var active bool
	err := q.QueryRow(`INSERT INTO people(id,name) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name RETURNING enabled`, u.ID, u.label()).Scan(&active)
	return active, err
}

func (q request) record(body string, edited bool) (response, error) {
	m := q.m
	spans, err := parseSpans(body, q.now)
	if err != nil {
		return say("Ничего не изменено. %s", err), nil
	}
	if edited {
		var count int
		var locked bool
		err = q.QueryRow("SELECT count(*),coalesce(min(start) < ?,0) FROM streams WHERE chat=? AND msg=? AND person=? AND void=0", q.closed, m.Chat.ID, m.ID, m.From.ID).Scan(&count, &locked)
		if err != nil {
			return response{}, err
		}
		if count == 0 {
			return say("Для правки нужна действующая запись. Пришли новое сообщение."), nil
		}
		if locked {
			return q.locked(), nil
		}
	}
	// Validate the entire batch before changing any rows.
	for _, s := range spans {
		if s.start.Unix() < q.closed {
			return q.locked(), nil
		}
		var id int64
		err = q.QueryRow(`SELECT id FROM streams WHERE person=? AND void=0 AND start<? AND finish>?
   AND NOT(chat=? AND msg=?) LIMIT 1`, m.From.ID, s.end.Unix(), s.start.Unix(), m.Chat.ID, m.ID).Scan(&id)
		if err == nil {
			return say("Пересечение с записью №%d. Ничего не изменено.", id), nil
		}
		if err != sql.ErrNoRows {
			return response{}, err
		}
	}
	if edited {
		if _, err = q.Exec("UPDATE streams SET void=1 WHERE chat=? AND msg=? AND person=? AND void=0", m.Chat.ID, m.ID, m.From.ID); err != nil {
			return response{}, err
		}
	}
	var b strings.Builder
	var total int64
	for _, s := range spans {
		res, err := q.Exec("INSERT INTO streams(person,region,start,finish,chat,msg) VALUES(?,?,?,?,?,?)", m.From.ID, s.region, s.start.Unix(), s.end.Unix(), m.Chat.ID, m.ID)
		if err != nil {
			return response{}, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return response{}, err
		}
		fmt.Fprintf(&b, "№%d · %s\n", id, s)
		total += s.minutes()
	}
	verb := "Записано"
	if edited {
		verb = "Обновлено"
	}
	return say("%s · %d мин\n%s", verb, total, strings.TrimSpace(b.String())), nil
}

func (q request) remove(id int64) (response, error) {
	var owner, start int64
	err := q.QueryRow("SELECT person,start FROM streams WHERE id=? AND void=0", id).Scan(&owner, &start)
	if err == sql.ErrNoRows || err == nil && owner != q.m.From.ID && !q.admin {
		return say("Запись не найдена."), nil
	}
	if err != nil {
		return response{}, err
	}
	if start < q.closed {
		return q.locked(), nil
	}
	_, err = q.Exec("UPDATE streams SET void=1 WHERE id=?", id)
	return say("Запись №%d отменена.", id), err
}

func (q request) history(id int64, p span) (response, error) {
	rows, err := q.Query(`SELECT id,start,finish,region FROM streams WHERE person=? AND void=0 AND start<? AND finish>? ORDER BY start DESC`, id, p.end.Unix(), p.start.Unix())
	if err != nil {
		return response{}, err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var n, a, z int64
		var r string
		if err = rows.Scan(&n, &a, &z, &r); err != nil {
			return response{}, err
		}
		fmt.Fprintf(&b, "№%d · %s\n", n, span{q.local(a), q.local(z), r})
	}
	if b.Len() == 0 {
		return say("За период записей нет."), rows.Err()
	}
	return say("Полные интервалы · ID %d\n%s", id, b.String()), rows.Err()
}
