package main

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

func amount(v string) (int64, bool) {
	whole, fraction, _ := strings.Cut(strings.ReplaceAll(v, ",", "."), ".")
	if whole == "" || len(whole) > 8 || len(fraction) > 2 {
		return 0, false
	}
	for _, d := range whole + fraction {
		if d < '0' || d > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(whole+(fraction + "00")[:2], 10, 64)
	return n, err == nil && n > 0
}
func money(n int64) string  { return fmt.Sprintf("%d,%02d", n/100, n%100) }
func number(n int64) string { return strconv.FormatInt(n, 10) }

const rateHelp = "Пример общей ставки за час\n/rate 123456 600\nОтдельно для ЕУ с указанной даты\n/rate 123456 750,50 еу 01.12.2026"

func (q request) rate(id int64, args []string) (response, error) {
	if len(args) < 1 || len(args) > 3 {
		return say(rateHelp), nil
	}
	cents, ok := amount(args[0])
	if !ok {
		return say(rateHelp), nil
	}
	regs := []string{"RU", "EU"}
	args = args[1:]
	if len(args) > 0 && region(args[0]) != "" {
		regs = []string{region(args[0])}
		args = args[1:]
	}
	since := day(q.now)
	if len(args) == 1 {
		var err error
		since, err = date(args[0], q.now.Location())
		if err != nil {
			return say("%s", err), nil
		}
	} else if len(args) > 1 {
		return say(rateHelp), nil
	}
	if since.Unix() < q.closed {
		return q.locked(), nil
	}
	for _, r := range regs {
		_, err := q.Exec(`INSERT INTO rates(person,region,since,cents) VALUES(?,?,?,?)
    ON CONFLICT(person,region,since) DO UPDATE SET cents=excluded.cents`, id, r, since.Unix(), cents)
		if err != nil {
			return response{}, err
		}
	}
	_, err := q.Exec("UPDATE people SET enabled=1 WHERE id=?", id)
	return say("ID %d · %s · %s %s/ч с %s. Доступ открыт.", id, strings.Join(regs, " и "), money(cents), q.currency, since.Format(dateLayout)), err
}

func (q request) rates(id int64) (response, error) {
	rows, err := q.Query("SELECT region,since,cents FROM rates WHERE person=? ORDER BY since DESC,region", id)
	if err != nil {
		return response{}, err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var r string
		var t, c int64
		if err = rows.Scan(&r, &t, &c); err != nil {
			return response{}, err
		}
		fmt.Fprintf(&b, "%s с %s · %s %s/ч\n", r, q.local(t).Format(dateLayout), money(c), q.currency)
	}
	if b.Len() == 0 {
		return say("Ставок пока нет."), rows.Err()
	}
	return say("Ставки · ID %d\n%s", id, b.String()), rows.Err()
}

type tariff struct{ since, cents int64 }
type employee struct {
	id       int64
	name     string
	minutes  map[string]int64
	missing  int64
	weighted int64 // Sum of minutes * hourly rate in minor currency units
}

func (e employee) total() int64 { return e.minutes["RU"] + e.minutes["EU"] }
func (e employee) pay() int64   { return (e.weighted + 30) / 60 }

// Split at each effective rate boundary, even within an overnight stream.
func (e *employee) add(r string, start, end int64, rates []tariff) {
	e.minutes[r] += (end - start) / 60
	i := sort.Search(len(rates), func(i int) bool { return rates[i].since > start })
	for start < end {
		next := end
		if i < len(rates) {
			next = min(next, rates[i].since)
		}
		mins := (next - start) / 60
		if i == 0 {
			e.missing += mins
		} else {
			e.weighted += mins * rates[i-1].cents
		}
		start = next
		i++
	}
}

type key struct {
	id     int64
	region string
}

func (q request) calculate(id int64, p span) ([]*employee, error) {
	rates := map[key][]tariff{}
	rows, err := q.Query("SELECT person,region,since,cents FROM rates WHERE (?=0 OR person=?) AND since<? ORDER BY since", id, id, p.end.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k key
		var t tariff
		if err = rows.Scan(&k.id, &k.region, &t.since, &t.cents); err != nil {
			return nil, err
		}
		rates[k] = append(rates[k], t)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows, err = q.Query(`SELECT s.person,p.name,s.region,s.start,s.finish FROM streams s JOIN people p ON p.id=s.person
 WHERE s.void=0 AND (?=0 OR s.person=?) AND s.start<? AND s.finish>? ORDER BY p.name,p.id,s.start`, id, id, p.end.Unix(), p.start.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var people []*employee
	var e *employee
	for rows.Next() {
		var k key
		var name string
		var start, end int64
		if err = rows.Scan(&k.id, &name, &k.region, &start, &end); err != nil {
			return nil, err
		}
		if e == nil || e.id != k.id {
			e = &employee{id: k.id, name: name, minutes: map[string]int64{}}
			people = append(people, e)
		}
		e.add(k.region, max(start, p.start.Unix()), min(end, p.end.Unix()), rates[k])
	}
	return people, rows.Err()
}

func safeCell(s string) string {
	for _, r := range strings.TrimSpace(s) {
		if strings.ContainsRune("@=+-＝＋－＠", r) {
			return "'" + s
		}
		break
	}
	return s
}

func (q request) report(id int64, p span, export bool) (response, error) {
	people, err := q.calculate(id, p)
	if err != nil {
		return response{}, err
	}
	from, to := p.start.Format(dateLayout), p.end.AddDate(0, 0, -1).Format(dateLayout)
	if len(people) == 0 {
		return say("%s — %s · стримов нет.", from, to), nil
	}
	var b strings.Builder
	var buf bytes.Buffer
	if export {
		buf.WriteString("\xef\xbb\xbf")
	}
	w := csv.NewWriter(&buf)
	w.Comma = ';'
	if export {
		w.Write([]string{"С", "По", "Telegram ID", "Стример", "РУ, мин", "ЕУ, мин", "Всего, мин", "Без ставки, мин", "К выплате, " + q.currency})
	}
	fmt.Fprintf(&b, "%s — %s\n", from, to)
	var total, pay, missing int64
	for _, e := range people {
		total += e.total()
		missing += e.missing
		sum := ""
		if e.missing == 0 {
			sum = money(e.pay())
			pay += e.pay()
		}
		if export {
			w.Write([]string{from, to, number(e.id), safeCell(e.name), number(e.minutes["RU"]), number(e.minutes["EU"]), number(e.total()), number(e.missing), sum})
			continue
		}
		fmt.Fprintf(&b, "\n%s · ID %d\nРУ %d мин · ЕУ %d мин\n%d мин (%d ч %02d мин)\n", e.name, e.id, e.minutes["RU"], e.minutes["EU"], e.total(), e.total()/60, e.total()%60)
		if sum == "" {
			fmt.Fprintf(&b, "⚠ Нет ставки для %d мин. Сумма не рассчитана.\n", e.missing)
		} else {
			fmt.Fprintf(&b, "К выплате %s %s\n", sum, q.currency)
		}
	}
	if export {
		w.Flush()
		if w.Error() != nil {
			return response{}, w.Error()
		}
	}
	if missing > 0 {
		fmt.Fprintf(&b, "\n⚠ Итог не рассчитан. Без ставки %d мин.", missing)
	} else if id == 0 {
		fmt.Fprintf(&b, "\nВсего %d мин · %s %s", total, money(pay), q.currency)
	}
	return response{text: strings.TrimSpace(b.String()), file: buf.Bytes()}, nil
}
