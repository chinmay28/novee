// Package guard decides whether a shell command only looks at a machine.
//
// The rule is a list of commands that read and never write. A command line
// passes when every command in it is on the list and nothing in it can write
// or run something else: no redirection, no substitution, no background job.
// Everything else is not refused, it is "not known to be read-only", and the
// caller asks the owner. The list is short on purpose: a wrong "no" costs one
// approval, a wrong "yes" changes somebody's machine.
package guard

import (
	"fmt"
	"path"
	"strings"
)

// ReadOnly reports whether command only reads. When it does not, why says
// which part of it stood in the way, in words fit to show the owner.
func ReadOnly(command string) (ok bool, why string) {
	segments, why := split(command)
	if why != "" {
		return false, why
	}
	if len(segments) == 0 {
		return false, "there is no command"
	}
	for _, words := range segments {
		if why := checkWords(words); why != "" {
			return false, why
		}
	}
	return true, ""
}

// split cuts a command line into its commands (at | || && ;) and each command
// into words, following the shell's quoting. It gives a reason instead when
// the line holds something that can write or run other commands.
func split(s string) (segments [][]string, why string) {
	var words []string
	var word strings.Builder
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	endSegment := func() bool {
		endWord()
		if len(words) == 0 {
			return false
		}
		segments = append(segments, words)
		words = nil
		return true
	}
	open := false // the last thing read was | || or &&, which needs a command after it
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		c := r[i]
		if c != ' ' && c != '\t' {
			open = false
		}
		next := rune(0)
		if i+1 < len(r) {
			next = r[i+1]
		}
		// Throwing errors away, or joining them to the output, writes nothing.
		if !inWord && c == '2' && next == '>' {
			rest := string(r[i+2:])
			skipped := false
			for _, quiet := range []string{"/dev/null", "&1"} {
				after := strings.TrimPrefix(rest, quiet)
				if after != rest && (after == "" || strings.ContainsRune(" \t|;&", rune(after[0]))) {
					i += 1 + len(quiet)
					skipped = true
					break
				}
			}
			if skipped {
				continue
			}
		}
		switch {
		case c == '\'':
			j := i + 1
			for j < len(r) && r[j] != '\'' {
				j++
			}
			if j == len(r) {
				return nil, "a quote is not closed"
			}
			word.WriteString(string(r[i+1 : j]))
			inWord = true
			i = j
		case c == '"':
			j := i + 1
			for ; j < len(r) && r[j] != '"'; j++ {
				if r[j] == '`' || (r[j] == '$' && j+1 < len(r) && r[j+1] == '(') {
					return nil, "it runs a command inside a command ($(...) or backquotes)"
				}
				if r[j] == '\\' && j+1 < len(r) {
					j++
				}
				word.WriteRune(r[j])
			}
			if j == len(r) {
				return nil, "a quote is not closed"
			}
			inWord = true
			i = j
		case c == '\\':
			if next == 0 {
				return nil, "it ends in a backslash"
			}
			word.WriteRune(next)
			inWord = true
			i++
		case c == '`' || (c == '$' && next == '('):
			return nil, "it runs a command inside a command ($(...) or backquotes)"
		case c == '>' || c == '<':
			return nil, "it redirects input or output (> or <)"
		case c == '\n' || c == '\r':
			return nil, "it has more than one line"
		case c == '(' || c == ')' || c == '{' || c == '}':
			if inWord && (c == '{' || c == '}') {
				word.WriteRune(c) // ${HOME}, a{b,c}
				continue
			}
			return nil, "it groups commands with ( ) or { }"
		case c == '|' || c == ';' || c == '&':
			if c == '&' && next != '&' {
				return nil, "it starts a background job (&)"
			}
			if (c == '|' || c == '&') && next == c {
				i++
			}
			if !endSegment() {
				return nil, "a command is missing around " + string(c)
			}
			open = c != ';'
			continue
		case c == ' ' || c == '\t':
			endWord()
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	endSegment()
	if open {
		return nil, "a command is missing at the end"
	}
	return segments, ""
}

func checkWords(words []string) string {
	name := words[0]
	if strings.Contains(name, "=") {
		return "it sets a variable for a command"
	}
	name = path.Base(name)
	rule, ok := readers[name]
	if !ok {
		return fmt.Sprintf("`%s` is not on the list of commands that only read", name)
	}
	if rule != nil {
		if why := rule(words[1:]); why != "" {
			return fmt.Sprintf("`%s` %s", name, why)
		}
	}
	return ""
}

// A rule looks at a command's arguments and gives a reason when they make it
// more than a reader; a nil rule means every argument is fine.
type rule func(args []string) string

// noFlags refuses arguments that are, or begin with, one of the given flags.
func noFlags(why string, flags ...string) rule {
	return func(args []string) string {
		for _, a := range args {
			for _, f := range flags {
				if a == f || (strings.HasPrefix(f, "--") && strings.HasPrefix(a, f+"=")) ||
					(len(f) == 2 && !strings.HasPrefix(a, "--") && strings.HasPrefix(a, f)) {
					return why
				}
			}
		}
		return ""
	}
}

// firstOf accepts only the given first arguments (leading options are skipped).
func firstOf(allowed ...string) rule {
	return func(args []string) string {
		for _, a := range args {
			if strings.HasPrefix(a, "-") {
				continue
			}
			for _, ok := range allowed {
				if a == ok {
					return ""
				}
			}
			return fmt.Sprintf("with `%s` can change things", a)
		}
		return ""
	}
}

// noWords refuses any argument that is one of the given words.
func noWords(words ...string) rule {
	return func(args []string) string {
		for _, a := range args {
			for _, w := range words {
				if a == w {
					return fmt.Sprintf("with `%s` changes things", a)
				}
			}
		}
		return ""
	}
}

// optionsOnly accepts no arguments but options: `hostname`, `hostname -I`.
func optionsOnly(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return "with a value sets it"
		}
	}
	return ""
}

func bare(args []string) string {
	if len(args) > 0 {
		return "with arguments can change things"
	}
	return ""
}

var readers = map[string]rule{
	// files and text
	"ls": nil, "cat": nil, "head": nil, "tail": nil, "wc": nil, "grep": nil, "egrep": nil, "fgrep": nil,
	"stat": nil, "file": nil, "du": nil, "df": nil, "tree": nil, "uniq": nil, "cut": nil, "tr": nil,
	"basename": nil, "dirname": nil, "readlink": nil, "realpath": nil, "md5sum": nil, "sha256sum": nil,
	"echo": nil, "printf": nil, "true": nil, "cd": nil, "pwd": nil, "test": nil, "[": nil, "which": nil,
	"sort": noFlags("with -o writes a file", "-o", "--output"),
	"find": noWords("-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls"),
	// the system
	"uptime": nil, "free": nil, "ps": nil, "pgrep": nil, "pstree": nil, "id": nil, "whoami": nil,
	"uname": nil, "arch": nil, "nproc": nil, "who": nil, "w": nil, "last": nil, "getent": nil,
	"lsblk": nil, "lscpu": nil, "lsusb": nil, "lspci": nil, "lsmod": nil, "lsb_release": nil,
	"sensors": nil, "vmstat": nil, "iostat": nil, "ss": nil, "vcgencmd": firstOf("measure_temp",
		"measure_volts", "measure_clock", "get_throttled", "get_mem", "get_config", "version", "commands"),
	"hostname":    optionsOnly,
	"date":        noFlags("with -s sets the clock", "-s", "--set"),
	"dmesg":       noFlags("with -c clears the log", "-c", "-C", "--clear", "--read-clear"),
	"env":         bare,
	"printenv":    nil,
	"mount":       bare,
	"top":         func(a []string) string { return need(a, "-b", "without -b never ends") },
	"ping":        func(a []string) string { return need(a, "-c", "without -c never ends") },
	"journalctl":  noFlags("with that option changes the journal", "--vacuum-size", "--vacuum-time", "--vacuum-files", "--rotate", "--flush", "--sync"),
	"systemctl":   firstOf("status", "show", "cat", "is-active", "is-enabled", "is-failed", "list-units", "list-unit-files", "list-timers", "list-dependencies"),
	"timedatectl": firstOf("status", "show"),
	"hostnamectl": firstOf("status"),
	"ip":          noWords("add", "del", "delete", "set", "flush", "change", "replace", "append", "netns", "exec"),
	"docker":      firstOf("ps", "images", "logs", "inspect", "version", "info", "top", "port"),
	"git":         firstOf("status", "log", "diff", "show", "rev-parse", "ls-files", "describe"),
	"nvidia-smi":  nil,
}

func need(args []string, flag, why string) string {
	for _, a := range args {
		if strings.HasPrefix(a, flag) {
			return ""
		}
	}
	return why
}
