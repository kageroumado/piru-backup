package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const file = "Piru-Backup.piruenc"

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func put(t *testing.T, s *Store, body string) {
	t.Helper()
	if _, err := s.Put("alex", file, strings.NewReader(body)); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, s *Store) string {
	t.Helper()
	f, _, err := s.Get("alex", file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, _ := io.ReadAll(f)
	return string(b)
}

func history(t *testing.T, s *Store) []string {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(s.dir, filesDir, "alex", historyDir, "*"))
	var out []string
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return out
}

func TestPasswords(t *testing.T) {
	s := open(t)
	password, err := s.AddUser("alex")
	if err != nil {
		t.Fatal(err)
	}
	for given, want := range map[string]bool{
		password:                              true,
		strings.ToUpper(password):             true,
		strings.ReplaceAll(password, "-", ""): true,
		password + "x":                        false,
		"":                                    false,
		strings.ReplaceAll(password, "-", "")[1:]: false,
	} {
		if ok, _ := s.Check("alex", given); ok != want {
			t.Errorf("Check(%q) = %v", given, ok)
		}
	}
	if ok, _ := s.Check("sam", ""); ok {
		t.Error("a user that does not exist got in with an empty password")
	}
	if _, err := s.AddUser("alex"); !errors.Is(err, ErrExists) {
		t.Errorf("adding twice: %v", err)
	}
	if _, err := s.AddUser("../alex"); !errors.Is(err, ErrBadName) {
		t.Errorf("a path as a name: %v", err)
	}
	again, err := s.ResetPassword("alex")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Check("alex", password); ok {
		t.Error("the old password still works")
	}
	if ok, _ := s.Check("alex", again); !ok {
		t.Error("the new password does not work")
	}
	b, _ := os.ReadFile(filepath.Join(s.dir, usersFile))
	if strings.Contains(string(b), again) {
		t.Error("users.json holds the password itself")
	}
	if err := s.RemoveUser("alex"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Check("alex", again); ok {
		t.Error("a removed user still gets in")
	}
}

type breaksOff struct{ sent bool }

func (b *breaksOff) Read(p []byte) (int, error) {
	if b.sent {
		return 0, io.ErrUnexpectedEOF
	}
	b.sent = true
	return copy(p, "half"), nil
}

func TestAnInterruptedUploadLeavesTheLastBackup(t *testing.T) {
	s := open(t)
	put(t, s, "whole")
	if _, err := s.Put("alex", file, &breaksOff{}); err == nil {
		t.Fatal("no error")
	}
	if got := read(t, s); got != "whole" {
		t.Errorf("the backup is %q", got)
	}
	left, _ := filepath.Glob(filepath.Join(s.dir, filesDir, "alex", ".upload-*"))
	if len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestTooLargeLeavesTheLastBackup(t *testing.T) {
	s := open(t)
	put(t, s, "small")
	s.MaxBytes = 8
	if _, err := s.Put("alex", file, strings.NewReader("123456789")); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v", err)
	}
	put(t, s, "12345678")
	if got := read(t, s); got != "12345678" {
		t.Errorf("the backup is %q", got)
	}
}

// write puts body as though it were uploaded at day.
func write(t *testing.T, s *Store, body string, day time.Time) {
	t.Helper()
	s.Now = func() time.Time { return day }
	put(t, s, body)
	if err := os.Chtimes(filepath.Join(s.dir, filesDir, "alex", file), day, day); err != nil {
		t.Fatal(err)
	}
}

func TestOlderCopies(t *testing.T) {
	s := open(t)
	s.Keep = 3
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for d := range 6 {
		for h := range 3 {
			write(t, s, fmt.Sprintf("day %d hour %d", d, h), day.AddDate(0, 0, d).Add(time.Duration(h)*time.Hour))
		}
	}
	// The current copy is day 5 hour 2. Today keeps every older one, the days before it their
	// last, and today counts as one of the three.
	want := "day 3 hour 2,day 4 hour 2,day 5 hour 0,day 5 hour 1"
	if got := strings.Join(history(t, s), ","); got != want {
		t.Errorf("history = %s\nwant      %s", got, want)
	}

	// A month without a backup costs nothing: the count is of days that have one.
	write(t, s, "later", day.AddDate(0, 2, 0))
	want = "day 3 hour 2,day 4 hour 2,day 5 hour 2"
	if got := strings.Join(history(t, s), ","); got != want {
		t.Errorf("after two months = %s\nwant             %s", got, want)
	}
}

// A coarse clock gives two uploads the same time. Each stays an older copy of its own.
func TestCopiesWrittenInTheSameInstantAreBothKept(t *testing.T) {
	s := open(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	write(t, s, "good", at)
	write(t, s, "junk", at)
	write(t, s, "last", at)
	if got := strings.Join(history(t, s), ","); got != "good,junk" {
		t.Errorf("after replacing, history = %s", got)
	}
	if err := s.Delete("alex", file); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(history(t, s), ","); got != "good,junk,last" {
		t.Errorf("after deleting, history = %s", got)
	}
}

func TestDeletingKeepsACopy(t *testing.T) {
	s := open(t)
	put(t, s, "a year of entries")
	if err := s.Delete("alex", file); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get("alex", file); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("still there: %v", err)
	}
	if got := history(t, s); len(got) != 1 || got[0] != "a year of entries" {
		t.Errorf("history = %v", got)
	}
}

func TestMoveTakesThePlaceOfTheOldFile(t *testing.T) {
	s := open(t)
	put(t, s, "old")
	if _, err := s.Put("alex", file+".part", strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Move("alex", file+".part", file, false); !errors.Is(err, ErrExists) {
		t.Errorf("without overwrite: %v", err)
	}
	created, err := s.Move("alex", file+".part", file, true)
	if err != nil || created {
		t.Fatalf("created %v, err %v", created, err)
	}
	if got := read(t, s); got != "new" {
		t.Errorf("the backup is %q", got)
	}
	if got := history(t, s); len(got) != 1 || got[0] != "old" {
		t.Errorf("history = %v", got)
	}
	if files, _ := s.List("alex"); len(files) != 1 {
		t.Errorf("files = %v", files)
	}
}

func TestNamesStayInTheFolder(t *testing.T) {
	s := open(t)
	for _, bad := range []string{"", ".", "..", "../x", "a/b", ".hidden", "history", `a\b`, strings.Repeat("a", 101)} {
		if _, err := s.Put("alex", bad, strings.NewReader("x")); !errors.Is(err, ErrBadName) {
			t.Errorf("Put(%q) = %v", bad, err)
		}
	}
}

func TestFileLimit(t *testing.T) {
	s := open(t)
	for i := range MaxFiles {
		if _, err := s.Put("alex", fmt.Sprint(i), strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put("alex", "more", strings.NewReader("x")); !errors.Is(err, ErrFull) {
		t.Errorf("err = %v", err)
	}
	if _, err := s.Put("alex", "0", strings.NewReader("y")); err != nil {
		t.Errorf("replacing at the limit: %v", err)
	}
}

func TestQuota(t *testing.T) {
	s := open(t)
	s.Quota = 4 << 20
	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for h := range 4 {
		write(t, s, fmt.Sprint(h), day.Add(time.Duration(h)*time.Hour))
	}
	if _, err := s.Put("alex", file, strings.NewReader("5")); !errors.Is(err, ErrFull) {
		t.Errorf("err = %v", err)
	}
	if got := read(t, s); got != "3" {
		t.Errorf("the backup is %q", got)
	}
	// Deleting moves a file to the older copies, so it makes no room.
	if err := s.Delete("alex", file); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put("alex", "another", strings.NewReader("5")); !errors.Is(err, ErrFull) {
		t.Errorf("after a deletion, err = %v", err)
	}
	// Tomorrow the day's last copy stands for it, and there is room again.
	s.Now = func() time.Time { return day.AddDate(0, 0, 1) }
	put(t, s, "tomorrow")
	if got := strings.Join(history(t, s), ","); got != "3" {
		t.Errorf("history = %s", got)
	}
}

func TestUploadsAtOnce(t *testing.T) {
	s := open(t)
	for range MaxUploads {
		if err := s.beginUpload("alex", s.dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put("alex", file, strings.NewReader("x")); !errors.Is(err, ErrBusy) {
		t.Errorf("err = %v", err)
	}
	s.endUpload("alex")
	put(t, s, "x")
}

func TestNamesThatAFileSystemMayTakeForOneAnother(t *testing.T) {
	for _, n := range []string{"history", "HISTORY", "History", "a.", "history.", "nul", "NUL.piruenc", "Com1", "lpt9.a.b"} {
		if ValidName(n) {
			t.Errorf("%q is a valid name", n)
		}
	}
	for _, n := range []string{"console", "com", "com10", "null.piruenc", "a.nul"} {
		if !ValidName(n) {
			t.Errorf("%q is refused", n)
		}
	}
	s := open(t)
	if _, err := s.AddUser("alex"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddUser("Alex"); !errors.Is(err, ErrExists) {
		t.Errorf("err = %v", err)
	}
}
