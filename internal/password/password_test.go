package password

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	for value, want := range map[string]bool{
		"1234567": false, "12345678": true, "        ": false,
		"пароль": false, "парольЯ1": true,
		strings.Repeat("x", 72): true, strings.Repeat("x", 73): false,
		strings.Repeat("я", 36): true, strings.Repeat("я", 37): false,
	} {
		if Valid(value) != want {
			t.Errorf("Valid(%q): want %t", value, want)
		}
	}
}
