// Package store keeps each user's backups as plain files: the current copy under its own name,
// and the copies it replaced in a history folder beside it.
//
//	<data>/users.json
//	<data>/files/<user>/Piru-Backup.piruenc
//	<data>/files/<user>/history/Piru-Backup.piruenc.20261224T091200.000000000Z
package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	usersFile  = "users.json"
	filesDir   = "files"
	historyDir = "history"
	stampForm  = "20060102T150405.000000000Z"
	// MaxFiles is how many files a user may keep at once, older copies aside.
	MaxFiles = 16
	// MaxUploads is how many files a user may send at once.
	MaxUploads = 4
	// leastCharge is what the smallest file counts for against the quota, so a quota is a limit
	// on the number of files too.
	leastCharge = 1 << 20
)

var (
	ErrBadName  = errors.New("a name is 1 to 100 letters, digits, dots, dashes or underscores, and starts with a letter or digit")
	ErrTooLarge = errors.New("larger than the server takes")
	ErrFull     = errors.New("the user already keeps as much as the server allows")
	ErrBusy     = errors.New("the user is already sending as many files as the server takes at once")
	ErrExists   = errors.New("already exists")
	ErrNoUser   = errors.New("no such user")
)

var (
	name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	// device is a name Windows opens as a device, whatever follows its first dot.
	device = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)
)

// ValidName reports whether s can name a user or a file. Letter case and trailing dots count for
// nothing here, as on the file systems that ignore them, and a device's name is refused on every
// system, so a data directory can move between them.
func ValidName(s string) bool {
	return name.MatchString(s) && !strings.HasSuffix(s, ".") && !strings.EqualFold(s, historyDir) &&
		!device.MatchString(s)
}

// Store is a data directory.
type Store struct {
	dir string
	// Keep is how many days with a backup keep that day's last older copy. 0 keeps none.
	Keep int
	// MaxBytes is the largest file taken.
	MaxBytes int64
	// Quota is how much a user's files and older copies may take together. A file under 1 MiB
	// counts as 1 MiB. At the quota new files are refused; older copies are never given up for them.
	Quota int64
	// Now is the clock.
	Now func() time.Time

	// mu covers every change to a file's name: a replacement and the older copy it leaves are
	// one step to anyone else.
	mu      sync.Mutex
	uploads map[string]int
}

// Open makes the data directory when it is missing.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, filesDir), 0o700); err != nil {
		return nil, err
	}
	return &Store{
		dir: dir, Keep: 30, MaxBytes: 256 << 20, Quota: 10 << 30, Now: time.Now, uploads: map[string]int{},
	}, nil
}

// ClearUploads removes what interrupted uploads left. Only the serving process calls it, before
// it takes requests.
func (s *Store) ClearUploads() error {
	left, err := filepath.Glob(filepath.Join(s.dir, filesDir, "*", ".upload-*"))
	if err != nil {
		return err
	}
	for _, f := range left {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	return nil
}

// MARK: users

// users maps a name to the hex SHA-256 of its password. A plain hash is enough because the
// server makes every password itself, from 100 random bits: there is nothing to guess.
func (s *Store) users() (map[string]string, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, usersFile))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	u := map[string]string{}
	if err := json.Unmarshal(b, &u); err != nil {
		return nil, fmt.Errorf("%s: %w", usersFile, err)
	}
	return u, nil
}

func (s *Store) saveUsers(u map[string]string) error {
	b, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	// Written whole beside the file and renamed over it, so the server reads the list as it was
	// or as it is.
	tmp, err := os.CreateTemp(s.dir, "."+usersFile+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(append(b, '\n')); err == nil {
		err = tmp.Sync()
	}
	if closed := tmp.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, usersFile))
}

// Users lists the names, sorted.
func (s *Store) Users() ([]string, error) {
	u, err := s.users()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(u))
	for n := range u {
		names = append(names, n)
	}
	slices.Sort(names)
	return names, nil
}

// AddUser adds a user and returns the password made for it.
func (s *Store) AddUser(user string) (string, error) { return s.setPassword(user, false) }

// ResetPassword gives an existing user a new password and returns it.
func (s *Store) ResetPassword(user string) (string, error) { return s.setPassword(user, true) }

func (s *Store) setPassword(user string, existing bool) (string, error) {
	if !ValidName(user) {
		return "", ErrBadName
	}
	u, err := s.users()
	if err != nil {
		return "", err
	}
	if _, ok := u[user]; ok != existing {
		if existing {
			return "", ErrNoUser
		}
		return "", ErrExists
	}
	if !existing {
		// Two names that differ in case alone share a folder on some file systems.
		for n := range u {
			if strings.EqualFold(n, user) {
				return "", ErrExists
			}
		}
	}
	password := newPassword()
	u[user] = hash(password)
	return password, s.saveUsers(u)
}

// RemoveUser ends a user's access. Their files stay on disk.
func (s *Store) RemoveUser(user string) error {
	u, err := s.users()
	if err != nil {
		return err
	}
	if _, ok := u[user]; !ok {
		return ErrNoUser
	}
	delete(u, user)
	return s.saveUsers(u)
}

// Check reports whether password is user's. users.json is read each time, so a user added while
// the server runs can connect at once.
func (s *Store) Check(user, password string) (bool, error) {
	u, err := s.users()
	if err != nil {
		return false, err
	}
	want, ok := u[user]
	same := subtle.ConstantTimeCompare([]byte(hash(password)), []byte(want)) == 1
	return ok && same, nil
}

// hash takes the password as printed, or typed without its dashes or in capitals.
func hash(password string) string {
	plain := strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(password))
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// newPassword is 100 random bits as four groups of five, short enough to type on a phone.
func newPassword() string {
	b := make([]byte, 13)
	rand.Read(b)
	t := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	return t[0:5] + "-" + t[5:10] + "-" + t[10:15] + "-" + t[15:20]
}

// MARK: files

// Info is one file.
type Info struct {
	Name     string
	Size     int64
	Modified time.Time
}

// Tag changes whenever the file is written.
func (i Info) Tag() string { return fmt.Sprintf(`"%x-%x"`, i.Modified.UnixNano(), i.Size) }

func (s *Store) folder(user string) (string, error) {
	if !ValidName(user) {
		return "", ErrBadName
	}
	dir := filepath.Join(s.dir, filesDir, user)
	return dir, os.MkdirAll(dir, 0o700)
}

// List is a user's files, by name, without their older copies.
func (s *Store) List(user string) ([]Info, error) {
	dir, err := s.folder(user)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, e := range entries {
		if !e.Type().IsRegular() || !ValidName(e.Name()) {
			continue
		}
		fi, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, Info{e.Name(), fi.Size(), fi.ModTime()})
	}
	return out, nil
}

// Get opens a user's file. The caller closes it.
func (s *Store) Get(user, file string) (*os.File, Info, error) {
	dir, err := s.folder(user)
	if err != nil {
		return nil, Info{}, err
	}
	if !ValidName(file) {
		return nil, Info{}, fs.ErrNotExist
	}
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		return nil, Info{}, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, Info{}, err
	}
	return f, Info{file, fi.Size(), fi.ModTime()}, nil
}

// Put stores body as a user's file. The file changes only once the whole body is on disk, so an
// upload that breaks off leaves the last backup as it was. It reports whether the file is new.
func (s *Store) Put(user, file string, body io.Reader) (created bool, err error) {
	dir, err := s.folder(user)
	if err != nil {
		return false, err
	}
	if !ValidName(file) {
		return false, ErrBadName
	}
	if err := s.beginUpload(user, dir); err != nil {
		return false, err
	}
	defer s.endUpload(user)
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, err := io.Copy(tmp, io.LimitReader(body, s.MaxBytes+1))
	if err != nil {
		return false, err
	}
	if n > s.MaxBytes {
		return false, ErrTooLarge
	}
	if err := tmp.Sync(); err != nil {
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkQuota(dir); err != nil {
		return false, err
	}
	return s.place(dir, tmp.Name(), file)
}

func (s *Store) beginUpload(user, dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uploads[user] >= MaxUploads {
		return ErrBusy
	}
	if err := s.checkQuota(dir); err != nil {
		return err
	}
	s.uploads[user]++
	return nil
}

func (s *Store) endUpload(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uploads[user]--; s.uploads[user] <= 0 {
		delete(s.uploads, user)
	}
}

// checkQuota fails when a user's folder, uploads and older copies included, is over the quota
// once the copies whose day has passed are gone.
func (s *Store) checkQuota(dir string) error {
	used, err := usage(dir)
	if err != nil || used <= s.Quota {
		return err
	}
	if err := s.prune(dir); err != nil {
		return err
	}
	if used, err = usage(dir); err != nil {
		return err
	}
	if used > s.Quota {
		return ErrFull
	}
	return nil
}

func usage(dir string) (int64, error) {
	var used int64
	err := filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			var fi fs.FileInfo
			if fi, err = e.Info(); err == nil {
				used += max(fi.Size(), leastCharge)
			}
		}
		// An upload that ended meanwhile.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	return used, err
}

// Move renames a user's file, taking the place of one already there when overwrite is set.
func (s *Store) Move(user, from, to string, overwrite bool) (created bool, err error) {
	dir, err := s.folder(user)
	if err != nil {
		return false, err
	}
	if !ValidName(from) {
		return false, fs.ErrNotExist
	}
	if !ValidName(to) {
		return false, ErrBadName
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	source := filepath.Join(dir, from)
	if _, err := os.Stat(source); err != nil {
		return false, err
	}
	if from == to {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(dir, to)); err == nil && !overwrite {
		return false, ErrExists
	}
	return s.place(dir, source, to)
}

// Delete takes a user's file away. It joins the older copies, so whoever holds the password
// cannot erase the backups with it.
func (s *Store) Delete(user, file string) error {
	dir, err := s.folder(user)
	if err != nil {
		return err
	}
	if !ValidName(file) {
		return fs.ErrNotExist
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Keep == 0 {
		return os.Remove(filepath.Join(dir, file))
	}
	if err := s.retire(dir, file); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, file)); err != nil {
		return err
	}
	return s.prune(dir)
}

// place gives source the name file, keeping what had that name as an older copy. The older copy
// is a second link to the same file, so the name is never without a backup in between.
func (s *Store) place(dir, source, file string) (created bool, err error) {
	target := filepath.Join(dir, file)
	_, err = os.Stat(target)
	created = errors.Is(err, fs.ErrNotExist)
	if err != nil && !created {
		return false, err
	}
	if created {
		// Counted here, under the lock, so uploads side by side cannot pass the limit together.
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false, err
		}
		kept := 0
		for _, e := range entries {
			if e.Type().IsRegular() && ValidName(e.Name()) && e.Name() != filepath.Base(source) {
				kept++
			}
		}
		if kept >= MaxFiles {
			return false, ErrFull
		}
	} else if s.Keep > 0 {
		if err := s.retire(dir, file); err != nil {
			return false, err
		}
	}
	if err := os.Rename(source, target); err != nil {
		return false, err
	}
	if err := syncDir(dir); err != nil {
		return created, err
	}
	return created, s.prune(dir)
}

// retire keeps a file as an older copy and leaves it where it is. The copy is named by when the
// file was written, which is the day it is a backup of. Two files written in the same tick of a
// coarse clock get names a nanosecond apart, so one never stands in for the other.
func (s *Store) retire(dir, file string) error {
	history := filepath.Join(dir, historyDir)
	if err := os.MkdirAll(history, 0o700); err != nil {
		return err
	}
	current := filepath.Join(dir, file)
	fi, err := os.Stat(current)
	if err != nil {
		return err
	}
	for at := fi.ModTime().UTC(); ; at = at.Add(time.Nanosecond) {
		older := filepath.Join(history, file+"."+at.Format(stampForm))
		err := linkOrCopy(current, older)
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		// The link a replacement left when it failed after making it.
		if kept, err := os.Stat(older); err == nil && os.SameFile(fi, kept) {
			return nil
		}
	}
}

// linkOrCopy copies on a file system without hard links, such as exFAT or some network mounts.
// It never writes over a file that has the new name.
func linkOrCopy(old, new string) error {
	err := os.Link(old, new)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	in, err := os.Open(old)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(new, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	if closed := out.Close(); err == nil {
		err = closed
	}
	if err != nil {
		os.Remove(new)
	}
	return err
}

// prune keeps the last copy of each file and day, for the newest Keep days that have one. The
// count is of days with a backup, never of days passed: a phone left in a drawer loses nothing.
func (s *Store) prune(dir string) error {
	history := filepath.Join(dir, historyDir)
	entries, err := os.ReadDir(history)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	copies := map[string][]string{}
	for _, e := range entries {
		cut := len(e.Name()) - len(stampForm)
		if cut < 2 || e.Name()[cut-1] != '.' {
			continue
		}
		file, stamp := e.Name()[:cut-1], e.Name()[cut:]
		if _, err := time.Parse(stampForm, stamp); err == nil {
			copies[file] = append(copies[file], stamp)
		}
	}
	for file, stamps := range copies {
		for _, stamp := range s.outdated(stamps) {
			if err := os.Remove(filepath.Join(history, file+"."+stamp)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) outdated(stamps []string) (out []string) {
	slices.Sort(stamps)
	slices.Reverse(stamps)
	today := s.Now().UTC().Format("20060102")
	days, day := 0, ""
	for _, stamp := range stamps {
		d := stamp[:8]
		if d != day {
			day = d
			days++
			if days <= s.Keep {
				continue
			}
		} else if d == today {
			// Today's copies all stay until tomorrow: a bad backup can follow a good one by
			// minutes.
			continue
		}
		out = append(out, stamp)
	}
	return out
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	// Windows and some network mounts cannot sync a directory; the rename stands either way.
	_ = d.Sync()
	return nil
}
