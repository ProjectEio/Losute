package profile

import (
	"strings"
	"unicode/utf8"
)

const MaxName = 24

func ValidName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= MaxName && !strings.ContainsAny(name, "\r\n\x00")
}
