package router

import (
	"slices"
	"strings"
	"testing"
)

func TestParseCommand(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		self     string
		wantCmd  string
		wantArgs []string
		wantOK   bool
	}{
		{name: "bare command", text: "/pen", self: "my_bot", wantCmd: "/pen", wantOK: true},
		{name: "uppercase command", text: "/GIGA", self: "my_bot", wantCmd: "/giga", wantOK: true},
		{name: "self mention", text: "/pen@my_bot", self: "my_bot", wantCmd: "/pen", wantOK: true},
		{name: "self mention case-insensitive", text: "/delreminder@My_Bot 42", self: "my_bot", wantCmd: "/delreminder", wantArgs: []string{"42"}, wantOK: true},
		{name: "other bot mention rejected", text: "/delreminder@unrelated_bot 42", self: "my_bot", wantOK: false},
		{name: "other bot bare command rejected", text: "/giga@unrelated_bot", self: "my_bot", wantOK: false},
		{name: "mention rejected when self empty", text: "/delreminder@my_bot 42", self: "", wantOK: false},
		{name: "empty target rejected", text: "/pen@", self: "my_bot", wantOK: false},
		{name: "not a command", text: "привет", self: "my_bot", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, args, ok := parseCommand(tc.text, tc.self)
			if ok != tc.wantOK || cmd != tc.wantCmd || !slices.Equal(args, tc.wantArgs) {
				t.Fatalf("parseCommand(%q, %q) = (%q, %v, %v), want (%q, %v, %v)",
					tc.text, tc.self, cmd, args, ok, tc.wantCmd, tc.wantArgs, tc.wantOK)
			}
		})
	}
}

func TestSosalRegex(t *testing.T) {
	shouldMatch := []string{
		"да?", "Да?", "ДА?", "da?", "да ?", "угу?", "ага?",
		"конечно?", "ну да?", "yes?", "yep?", "yeah?",
		"ок?", "окей?", "точно?", "реально?", "так?",
		"всё так?", "все так?", "именно?", "верно?",
	}
	shouldNotMatch := []string{
		"да", "угу", "ага", "конечно", "yes",
		"да!", "да.", "привет?", "нет?", "может?",
		"да конечно?", "ну привет?", "",
	}

	for _, s := range shouldMatch {
		if !sosalRe.MatchString(strings.TrimSpace(s)) {
			t.Errorf("expected match for %q", s)
		}
	}
	for _, s := range shouldNotMatch {
		if sosalRe.MatchString(strings.TrimSpace(s)) {
			t.Errorf("expected no match for %q", s)
		}
	}
}
