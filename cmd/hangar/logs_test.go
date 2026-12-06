package main

import (
	"strings"
	"testing"
)

func TestParseLogsArgs(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want logsOptions
	}{
		{"defaults", nil, logsOptions{lines: 50}},
		{"count", []string{"120"}, logsOptions{lines: 120}},
		{"count last", []string{"-f", "10"}, logsOptions{lines: 10, follow: true}},
		{"follow long", []string{"--follow"}, logsOptions{lines: 50, follow: true}},
		{"priority", []string{"-p", "warn"}, logsOptions{lines: 50, priority: "warning"}},
		{"error alias", []string{"--priority", "error"}, logsOptions{lines: 50, priority: "err"}},
		{"priority equals", []string{"--priority=debug"}, logsOptions{lines: 50, priority: "debug"}},
		{"since", []string{"--since", "1 hour ago"}, logsOptions{lines: 50, since: "1 hour ago"}},
		{"since equals", []string{"--since=2026-01-01"}, logsOptions{lines: 50, since: "2026-01-01"}},
		{"everything", []string{"25", "-f", "--priority", "info", "--since", "today"}, logsOptions{lines: 25, follow: true, priority: "info", since: "today"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseLogsArgs(c.args)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("parseLogsArgs(%v) = %+v, want %+v", c.args, got, c.want)
			}
		})
	}
}

func TestParseLogsArgsRejects(t *testing.T) {
	for name, args := range map[string][]string{
		"zero":           {"0"},
		"too many":       {"100001"},
		"not a number":   {"abc"},
		"unknown flag":   {"--tail"},
		"missing count":  {"-p"},
		"missing since":  {"--since"},
		"empty since":    {"--since="},
		"bad priority":   {"--priority", "verbose"},
		"empty priority": {"--priority="},
		"other flag":     {"-n", "5"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseLogsArgs(args); err == nil {
				t.Fatalf("parseLogsArgs(%v) should fail", args)
			}
		})
	}
}

func TestParseLogsArgsAcceptsBounds(t *testing.T) {
	for _, n := range []string{"1", "100000"} {
		if _, err := parseLogsArgs([]string{n}); err != nil {
			t.Errorf("count %s should be accepted: %v", n, err)
		}
	}
}

func TestJournalArgs(t *testing.T) {
	args := journalArgs("hangar.service", logsOptions{lines: 50})
	want := []string{"-u", "hangar.service", "--no-pager", "-o", "short-iso", "-n", "50"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Errorf("journalArgs = %v, want %v", args, want)
	}

	args = journalArgs("hangar.service", logsOptions{lines: 5, follow: true, priority: "warning", since: "1 hour ago"})
	want = []string{"-u", "hangar.service", "--no-pager", "-o", "short-iso", "-n", "5", "-p", "warning", "--since", "1 hour ago", "-f"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Errorf("journalArgs = %v, want %v", args, want)
	}
}

// A --since value is passed as one argv element, so shell metacharacters
// can never be executed (LOG-16: no shell invocation).
func TestJournalArgsNeverSplitsSince(t *testing.T) {
	injection := "2026-01-01; touch /tmp/pwned"
	args := journalArgs("hangar.service", logsOptions{lines: 1, since: injection})
	found := -1
	for i, a := range args {
		if a == "--since" {
			found = i
			break
		}
	}
	if found < 0 || found+1 >= len(args) {
		t.Fatalf("--since missing from %v", args)
	}
	if args[found+1] != injection {
		t.Errorf("since = %q, want the literal value", args[found+1])
	}
	for _, a := range args {
		if a == "touch" || a == "/tmp/pwned" {
			t.Errorf("value was split into %v", args)
		}
	}
}

func TestCanonicalPriority(t *testing.T) {
	for in, want := range map[string]string{
		"debug": "debug", "INFO": "info", "notice": "notice",
		"warn": "warning", "warning": "warning",
		"err": "err", "error": "err", "crit": "crit",
		"alert": "alert", "emerg": "emerg",
	} {
		got, err := canonicalPriority(in)
		if err != nil || got != want {
			t.Errorf("canonicalPriority(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := canonicalPriority("trace"); err == nil {
		t.Error("unknown level must fail")
	}
}
