package target

import "testing"

func TestParse(t *testing.T) {
	good := []struct {
		in   string
		want Target
	}{
		{"pi5", Target{Host: "pi5"}},
		{"chinmay@pi5", Target{User: "chinmay", Host: "pi5"}},
		{"root@192.168.1.30:2222", Target{User: "root", Host: "192.168.1.30", Port: 2222}},
		{"ssh://user@box-2.lan", Target{User: "user", Host: "box-2.lan"}},
		{" nas:22 ", Target{Host: "nas", Port: 22}},
	}
	for _, c := range good {
		got, err := Parse(c.in)
		if err != nil || got != c.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
	// Anything that ssh could read as an option or a second word is refused.
	bad := []string{"", "-oProxyCommand=id", "user@-host", "a b", "host:0", "host:99999", "host:x",
		"us er@host", "-l@host", "host;id", "host$(id)", "a..b", "@host", "user@", "host.", "[::1]"}
	for _, in := range bad {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %+v, want an error", in, got)
		}
	}
}

func TestStringRoundTrip(t *testing.T) {
	for _, s := range []string{"pi5", "chinmay@pi5", "chinmay@pi5:2222", "10.0.0.5:22"} {
		tg, err := Parse(s)
		if err != nil || tg.String() != s {
			t.Errorf("round trip of %q gave %q, %v", s, tg.String(), err)
		}
	}
}

func TestBareAndWithHost(t *testing.T) {
	a, _ := Parse("chinmay@pi5:2222")
	if !a.Bare() {
		t.Error("pi5 should be a bare name")
	}
	b := a.WithHost("pi5.local")
	if b.Bare() || b.User != "chinmay" || b.Port != 2222 || a.Host != "pi5" {
		t.Errorf("WithHost gave %+v and left %+v", b, a)
	}
}
