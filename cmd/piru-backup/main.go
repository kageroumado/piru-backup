// Command piru-backup keeps Piru's encrypted backups on a server of your own.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/kageroumado/piru-backup/internal/dav"
	"github.com/kageroumado/piru-backup/internal/store"
)

const usage = `piru-backup keeps Piru's encrypted backups on a server of your own.

  piru-backup serve                 answer Piru
  piru-backup user add NAME         add someone, and print the password made for them
  piru-backup user password NAME    make them a new password
  piru-backup user remove NAME      end their access; their files stay
  piru-backup user list
  piru-backup version

Every command reads the data directory from -data or PIRU_BACKUP_DATA.
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "piru-backup:", err)
		}
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return flag.ErrHelp
	}
	switch args[0] {
	case "serve":
		return serve(args[1:])
	case "user":
		return user(args[1:], out)
	case "version", "-version", "--version":
		fmt.Fprintln(out, "piru-backup", dav.Release)
		return nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return flag.ErrHelp
	}
}

func openStore(dir string) (*store.Store, error) {
	if dir == "" {
		return nil, errors.New("name the data directory with -data or PIRU_BACKUP_DATA")
	}
	return store.Open(dir)
}

func user(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("user", flag.ContinueOnError)
	data := fs.String("data", os.Getenv("PIRU_BACKUP_DATA"), "the data directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	verb, name := fs.Arg(0), fs.Arg(1)
	if verb == "list" && fs.NArg() == 1 {
		names, err := st.Users()
		for _, n := range names {
			fmt.Fprintln(out, n)
		}
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("user add NAME, user password NAME, user remove NAME or user list")
	}
	var password string
	switch verb {
	case "add":
		password, err = st.AddUser(name)
	case "password":
		password, err = st.ResetPassword(name)
	case "remove":
		return st.RemoveUser(name)
	default:
		return fmt.Errorf("unknown command: user %s", verb)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	fmt.Fprintf(out, "User name: %s\nPassword:  %s\n\nThe password is not shown again.\n", name, password)
	return nil
}

func envInt(name string, fallback int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a number", name, v)
	}
	return n, nil
}

func serve(args []string) error {
	keepDefault, err := envInt("PIRU_BACKUP_KEEP", 30)
	if err != nil {
		return err
	}
	sizeDefault, err := envInt("PIRU_BACKUP_MAX_MB", 256)
	if err != nil {
		return err
	}
	quotaDefault, err := envInt("PIRU_BACKUP_QUOTA_MB", 10240)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	data := fs.String("data", os.Getenv("PIRU_BACKUP_DATA"), "the data directory")
	listen := fs.String("listen", cmp.Or(os.Getenv("PIRU_BACKUP_LISTEN"), "127.0.0.1:8788"), "the address to listen on")
	keep := fs.Int("keep", keepDefault, "days of older copies to keep, one a day; 0 keeps none")
	maxMB := fs.Int("max-mb", sizeDefault, "the largest backup taken, in MiB")
	quotaMB := fs.Int("quota-mb", quotaDefault, "the most one user may keep, older copies included, in MiB")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("serve takes no argument %q", fs.Arg(0))
	}
	if *keep < 0 || *maxMB < 1 || *quotaMB < *maxMB {
		return errors.New("-keep is 0 or more, -max-mb is 1 or more, and -quota-mb is no less than -max-mb")
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	st.Keep = *keep
	st.MaxBytes = int64(*maxMB) << 20
	st.Quota = int64(*quotaMB) << 20
	users, err := st.Users()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	srv := (&dav.Server{Store: st, Log: log}).HTTPServer(*listen)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	// After the port is taken: a second server started on the same data directory by mistake
	// stops above, with the first one's uploads untouched.
	if err := st.ClearUploads(); err != nil {
		return err
	}
	log.Info("piru-backup serving", "release", dav.Release, "listen", ln.Addr().String(), "users", len(users),
		"keep_days", *keep, "max_mb", *maxMB, "quota_mb", *quotaMB)
	if len(users) == 0 {
		log.Warn("nobody can connect yet: add someone with `piru-backup user add NAME`")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}
