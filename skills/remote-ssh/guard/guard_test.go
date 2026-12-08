package guard

import "testing"

func TestReadOnly(t *testing.T) {
	reads := []string{
		"ls",
		"ls -la /var/log",
		"/usr/bin/ls -la",
		"df -h | grep sda",
		"uptime && free -m; df -h",
		"cat /etc/os-release || true",
		`grep -r "a > b" /etc/hosts`,
		`grep 'x; rm -rf /' notes.txt`,
		"echo ${HOME}",
		"find /var/log -name '*.log' -mtime -1",
		"systemctl status ssh",
		"systemctl --user list-timers",
		"journalctl -u ssh -n 50 --no-pager",
		"docker ps -a",
		"ip -br addr",
		"vcgencmd measure_temp",
		"top -b -n 1 | head -20",
		"hostname -I",
		"sort -u names.txt",
		"ping -c 2 pi5",
		"ls a\\ b",
	}
	for _, c := range reads {
		if ok, why := ReadOnly(c); !ok {
			t.Errorf("ReadOnly(%q) = false (%s), want true", c, why)
		}
	}
	changes := []string{
		"",
		"   ",
		"rm -rf /tmp/x",
		"sudo ls",
		"ls; rm x",
		"ls && reboot",
		"ls | sh",
		"ls | xargs rm",
		"echo hi > /etc/motd",
		"cat < /dev/sda",
		"echo $(rm x)",
		"echo `rm x`",
		`echo "$(rm x)"`,
		"ls & rm x",
		"sleep 100 &",
		"ls\nrm x",
		"(rm x)",
		"{ rm x; }",
		"FOO=1 ls",
		"find . -delete",
		"find . -exec rm {} ;",
		"sort -o /etc/passwd x",
		"sort -o/etc/passwd x",
		"sort --output=/etc/passwd x",
		"systemctl restart ssh",
		"systemctl --user stop x",
		"docker rm -f web",
		"ip link set eth0 down",
		"hostname newname",
		"date -s tomorrow",
		"dmesg -C",
		"journalctl --vacuum-size=1M",
		"git push",
		"env rm x",
		"top",
		"ping pi5",
		"mount /dev/sda1 /mnt",
		"vcgencmd display_power 0",
		"ls 'unclosed",
		`ls "unclosed`,
		"ls |",
		"| ls",
		"ls ;; ls",
		"awk 'BEGIN{system(\"id\")}'",
		"tee /etc/x",
		"ls \\",
	}
	for _, c := range changes {
		if ok, why := ReadOnly(c); ok || why == "" {
			t.Errorf("ReadOnly(%q) = %v, %q; want false with a reason", c, ok, why)
		}
	}
}

func TestReasonNamesTheCommand(t *testing.T) {
	_, why := ReadOnly("df -h && sudo reboot")
	if why != "`sudo` is not on the list of commands that only read" {
		t.Errorf("reason = %q", why)
	}
}

func TestErrorsThrownAwayIsStillReading(t *testing.T) {
	for _, c := range []string{
		"systemctl status cron 2>/dev/null",
		"systemctl status cron 2>/dev/null || systemctl status crond 2>/dev/null",
		"df -h 2>&1 | head -3",
		"ls /root 2>&1",
	} {
		if ok, why := ReadOnly(c); !ok {
			t.Errorf("%q should pass: %s", c, why)
		}
	}
	for _, c := range []string{
		"ls 2>/dev/nullx",
		"ls 2>/dev/sda",
		"ls 2>/tmp/x",
		"ls 2>>/dev/null",
		"ls >/dev/null",
		"echo a2>/dev/null",
		"ls 2>&1>/tmp/x",
		"ls 2>/dev/null > /tmp/x",
	} {
		if ok, _ := ReadOnly(c); ok {
			t.Errorf("%q should need approval", c)
		}
	}
}
