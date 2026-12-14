package password

import (
	"strings"
	"unicode/utf8"
)

// Valid проверяет новый пароль. bcrypt принимает не более 72 байт.
func Valid(value string) bool {
	return len(value) <= 72 && utf8.RuneCountInString(value) >= 8 && strings.TrimSpace(value) != ""
}
