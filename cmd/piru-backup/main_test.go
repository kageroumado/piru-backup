package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/kageroumado/piru-backup/internal/dav"
)

func TestVersion(t *testing.T) {
	for _, arg := range []string{"version", "-version", "--version"} {
		var out bytes.Buffer
		if err := run([]string{arg}, &out); err != nil {
			t.Fatal(err)
		}
		if got, want := out.String(), "piru-backup "+dav.Release+"\n"; got != want {
			t.Errorf("%s printed %q, want %q", arg, got, want)
		}
	}
}

func TestUserCommands(t *testing.T) {
	data := t.TempDir()
	ask := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(append([]string{"user", "-data", data}, args...), &out)
		return out.String(), err
	}
	added, err := ask("add", "alex")
	if err != nil || !strings.Contains(added, "User name: alex\nPassword:  ") {
		t.Fatalf("add printed %q, err %v", added, err)
	}
	if _, err := ask("add", "alex"); err == nil {
		t.Error("the same name was added twice")
	}
	if _, err := ask("add", "../alex"); err == nil {
		t.Error("a path was added as a name")
	}
	again, err := ask("password", "alex")
	if err != nil || again == added {
		t.Errorf("password printed %q, err %v", again, err)
	}
	if list, _ := ask("list"); list != "alex\n" {
		t.Errorf("list printed %q", list)
	}
	if _, err := ask("remove", "alex"); err != nil {
		t.Error(err)
	}
	if list, _ := ask("list"); list != "" {
		t.Errorf("after remove, list printed %q", list)
	}
}
