// Package utils — утилиты общего назначения: HTTP-ответы, работа с датами.
package utils

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

func MakeResponse(w http.ResponseWriter, statusCode int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(v)
}

func MonthToInt(m time.Month) int {
	// time.Month нумеруется с 1 (January == 1), поэтому свитч не нужен (ЛР №7)
	return int(m)
}

func ParseMonthYear(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("empty date")
	}
	re := regexp.MustCompile(`^\d{2}-\d{4}$`)
	if !re.MatchString(s) {
		return time.Time{}, fmt.Errorf("not compiles XX-XXXX")
	}

	parts := regexp.MustCompile(`-`).Split(s, -1)
	first, err := strconv.Atoi(parts[0])
	if err != nil {
		return time.Time{}, fmt.Errorf("not number 1")
	}

	second, err := strconv.Atoi(parts[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("not number 2")
	}

	t := time.Date(second, time.Month(first), 1, 0, 0, 0, 0, time.UTC)
	return t, nil
}

func DateString(t time.Time) string {
	var s string
	if t.IsZero() {
		return ""
	}
	if m := MonthToInt(t.Month()); m < 10 {
		s = "0" + strconv.Itoa(m)
	} else {
		s = strconv.Itoa(m)
	}
	s += "-" + strconv.Itoa(t.Year())
	return s
}
