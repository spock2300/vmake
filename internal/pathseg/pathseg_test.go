package pathseg

import "testing"

func TestValidate(t *testing.T) {
	valid := []string{"app", "my-org", "my_org", "a.b", "foo..bar", ".hidden", "1", "board"}
	for _, seg := range valid {
		if err := Validate(seg); err != nil {
			t.Errorf("Validate(%q) unexpected error: %v", seg, err)
		}
	}

	invalid := []string{
		"",
		".",
		"..",
		"a/b",
		`a\b`,
		"a b",
		"name ",
		"name.",
		"a\x00b",
		"a\x1fb",
		"a\x7fb",
		`a<b`,
		`a>b`,
		"a:b",
		`a"b`,
		"a|b",
		"a?b",
		"a*b",
		"CON",
		"con",
		"nul.txt",
		"COM1",
		"com9.log",
		"LPT9",
		"lpt1.tar.gz",
	}
	for _, seg := range invalid {
		if err := Validate(seg); err == nil {
			t.Errorf("Validate(%q) = nil, want error", seg)
		}
	}
}
