package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const dateLayout = "02.01.2006"

type span struct {
	start, end time.Time
	region     string
}

func (s span) minutes() int64 { return int64(s.end.Sub(s.start) / time.Minute) }
func (s span) String() string {
	format := "15:04"
	if !day(s.start).Equal(day(s.end)) {
		format = "02.01 15:04"
	}
	return fmt.Sprintf("%s–%s %s · %d мин", s.start.Format("02.01 15:04"), s.end.Format(format), s.region, s.minutes())
}
func day(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}
func month(t time.Time) time.Time { return day(t).AddDate(0, 0, 1-t.Day()) }
func date(v string, loc *time.Location) (time.Time, error) {
	for _, layout := range []string{dateLayout, "2006-01-02"} {
		if d, e := time.ParseInLocation(layout, v, loc); e == nil && d.Year() >= 2000 && d.Year() <= 2100 {
			return d, nil
		}
	}
	return time.Time{}, fmt.Errorf("Укажи дату в формате ДД.ММ.ГГГГ, например 01.12.2026.")
}
func period(args []string, now time.Time) (span, error) {
	a, b := month(now), day(now)
	var err error
	switch len(args) {
	case 0:
	case 1:
		switch args[0] {
		case "сегодня", "today":
			a = b
		case "вчера", "yesterday":
			a = b.AddDate(0, 0, -1)
			b = a
		case "прошлый", "prev":
			b = a.AddDate(0, 0, -1)
			a = month(b)
		default:
			a, err = date(args[0], now.Location())
			b = a
		}
	case 2:
		a, err = date(args[0], now.Location())
		if err == nil {
			b, err = date(args[1], now.Location())
		}
	default:
		return span{}, fmt.Errorf("Укажи одну дату или две через пробел.")
	}
	if err != nil {
		return span{}, err
	}
	if b.Before(a) {
		return span{}, fmt.Errorf("Конец периода раньше начала.")
	}
	return span{start: a, end: b.AddDate(0, 0, 1)}, nil
}

func region(v string) string {
	switch strings.ToLower(v) {
	case "ру", "ru":
		return "RU"
	case "еу", "eu", "еy", "eу", "ey", "ев":
		return "EU"
	}
	return ""
}

var intervalRE = regexp.MustCompile("^([0-9]{1,2})[:.]([0-9]{2})[[:space:]]*[-–—−][[:space:]]*([0-9]{1,2})[:.]([0-9]{2})[[:space:]]*([а-яa-z]*)$")
var dateRE = regexp.MustCompile("^([0-9]{2}[.][0-9]{2}[.][0-9]{4}|[0-9]{4}-[0-9]{2}-[0-9]{2})([[:space:]]+|$)")
var looksLikeTime = regexp.MustCompile("^[0-9]{1,4}[:.-][0-9]")

const example = "Пример записи\n23:50-00:55 еу\nИли укажи дату начала\n20.12.2026 23:50-00:55 ру"

func clock(d time.Time, m int) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), m/60, m%60, 0, 0, d.Location())
}

// Each undated interval is the latest completed occurrence at message time.
func parseSpans(input string, sent time.Time) ([]span, error) {
	input = strings.TrimSpace(strings.ToLower(input))
	var explicit time.Time
	if m := dateRE.FindStringSubmatch(input); m != nil {
		d, err := date(m[1], sent.Location())
		if err != nil {
			return nil, err
		}
		explicit = d
		input = input[len(m[0]):]
	}
	lines := strings.FieldsFunc(input, func(r rune) bool { return r == '\n' || r == ',' || r == ';' || r == '\r' })
	var out []span
	regions := map[string]bool{}
	common := ""
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if r := region(line); r != "" {
			if common != "" && common != r {
				return nil, fmt.Errorf("Укажи регион рядом с каждым интервалом.")
			}
			common = r
			continue
		}
		m := intervalRE.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("Не понял строку «%.60s». %s", line, example)
		}
		h1, _ := strconv.Atoi(m[1])
		n1, _ := strconv.Atoi(m[2])
		h2, _ := strconv.Atoi(m[3])
		n2, _ := strconv.Atoi(m[4])
		a, b := h1*60+n1, h2*60+n2
		if h1 >= 24 || h2 >= 24 || n1 >= 60 || n2 >= 60 || a == b {
			return nil, fmt.Errorf("Проверь время. Нужны разные значения от 00:00 до 23:59.")
		}
		r := region(m[5])
		if m[5] != "" && r == "" {
			return nil, fmt.Errorf("Выбери ру или еу.")
		}
		if r != "" {
			regions[r] = true
		}
		d := explicit
		if d.IsZero() {
			d = day(sent)
			if clock(d, b).After(sent) {
				d = d.AddDate(0, 0, -1)
			}
			if b < a {
				d = d.AddDate(0, 0, -1)
			}
		}
		if b < a {
			b += 1440
		}
		s := span{clock(d, a), clock(d, b), r}
		if s.end.After(sent) || !s.end.After(s.start) {
			return nil, fmt.Errorf("Можно добавить только завершённый стрим. Проверь дату и время.")
		}
		for _, prev := range out {
			if prev.start.Before(s.end) && s.start.Before(prev.end) {
				return nil, fmt.Errorf("Интервалы в сообщении пересекаются. Проверь время.")
			}
		}
		out = append(out, s)
	}
	if len(out) == 0 || len(out) > 30 {
		return nil, fmt.Errorf("Пришли от 1 до 30 интервалов. %s", example)
	}
	if common == "" && len(regions) == 1 {
		for k := range regions {
			common = k
		}
	}
	for i := range out {
		if out[i].region == "" {
			out[i].region = common
		}
		if out[i].region == "" {
			return nil, fmt.Errorf("Укажи ру или еу для каждого интервала.")
		}
	}
	return out, nil
}
