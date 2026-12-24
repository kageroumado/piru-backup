package dav

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kageroumado/piru-backup/internal/store"
)

type server struct {
	*testing.T
	url       string
	passwords map[string]string
}

func start(t *testing.T) server {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.MaxBytes = 1 << 10
	s := server{t, "", map[string]string{}}
	for _, u := range []string{"alex", "sam"} {
		if s.passwords[u], err = st.AddUser(u); err != nil {
			t.Fatal(err)
		}
	}
	h := httptest.NewServer(&Server{Store: st, Log: slog.New(slog.DiscardHandler)})
	t.Cleanup(h.Close)
	s.url = h.URL
	return s
}

func (s server) ask(user, method, path, body string, headers ...string) (int, string, http.Header) {
	s.Helper()
	r, err := http.NewRequest(method, s.url+path, strings.NewReader(body))
	if err != nil {
		s.Fatal(err)
	}
	if user != "" {
		r.SetBasicAuth(user, s.passwords[user])
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		s.Fatal(err)
	}
	defer a.Body.Close()
	b, _ := io.ReadAll(a.Body)
	return a.StatusCode, string(b), a.Header
}

func (s server) want(status int, user, method, path, body string, headers ...string) string {
	s.Helper()
	got, answer, _ := s.ask(user, method, path, body, headers...)
	if got != status {
		s.Errorf("%s %s as %q = %d, want %d", method, path, user, got, status)
	}
	return answer
}

func TestNobodyGetsInWithoutAPassword(t *testing.T) {
	s := start(t)
	for _, m := range []string{"OPTIONS", "GET", "PUT", "DELETE", "MOVE", "PROPFIND", "MKCOL"} {
		s.want(401, "", m, "/a", "")
	}
	s.passwords["stranger"] = "x"
	s.want(401, "stranger", "PROPFIND", "/", "")
}

// The answer a person or a monitor reads to learn what runs here.
func TestHealthNamesTheRelease(t *testing.T) {
	s := start(t)
	want := `{"release":"` + Release + `","service":"piru-backup"}` + "\n"
	if b := s.want(200, "", "GET", "/.health", ""); b != want {
		t.Errorf("health = %q, want %q", b, want)
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(Release) {
		t.Errorf("Release = %q, want MAJOR.MINOR.PATCH", Release)
	}
}

// An upload that hangs up, stalls or is malformed fails without the caller's address in the log.
func TestTheLogHoldsNoAddress(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	password, err := st.AddUser("alex")
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	srv := &Server{Store: st, Log: slog.New(slog.NewTextHandler(&log, nil)), UploadTime: 200 * time.Millisecond}
	done := make(chan struct{})
	h := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.ServeHTTP(w, r)
		done <- struct{}{}
	}))
	h.Start()
	t.Cleanup(h.Close)

	head := "PUT /a HTTP/1.1\r\nHost: backup.example.org\r\nAuthorization: Basic " +
		base64.StdEncoding.EncodeToString([]byte("alex:"+password)) + "\r\n"
	for _, upload := range []struct {
		name, rest string
		hangUp     bool
	}{
		{"hangs up", "Content-Length: 100\r\n\r\nhalf", true},
		{"stalls", "Content-Length: 100\r\n\r\nhalf", false},
		{"malformed", "Transfer-Encoding: chunked\r\n\r\nzz\r\n", false},
	} {
		c, err := net.Dial("tcp", h.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(c, head+upload.rest)
		if upload.hangUp {
			c.Close()
		}
		<-done
		c.Close()
		if strings.Contains(log.String(), "127.0.0.1") {
			t.Errorf("an upload that %s logged an address: %s", upload.name, log.String())
		}
	}
	if files, _ := st.List("alex"); len(files) != 0 {
		t.Errorf("a broken upload left %v", files)
	}
}

// The requests Piru sends, in its order.
func TestABackup(t *testing.T) {
	s := start(t)
	const file = "/Piru-Backup.piruenc"
	s.want(207, "alex", "PROPFIND", "/", "", "Depth", "0")
	s.want(404, "alex", "GET", file, "")
	for i, body := range []string{"one", "two"} {
		s.want(201, "alex", "PUT", file+".part", body)
		// Behind a proxy, the address Piru names is https and another host.
		s.want([]int{201, 204}[i], "alex", "MOVE", file+".part", "",
			"Destination", "https://backup.example.org"+file, "Overwrite", "T")
	}
	if b := s.want(200, "alex", "GET", file, ""); b != "two" {
		t.Errorf("the backup is %q", b)
	}
	s.want(404, "alex", "GET", file+".part", "")
	s.want(404, "sam", "GET", file, "")
}

// A caller without a password cannot hold a connection by promising a body: the request has
// requestTime, and only an upload with a password gets longer.
func TestOnlyAPasswordBuysTimeForABody(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	password, err := st.AddUser("alex")
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{Store: st, Log: slog.New(slog.DiscardHandler)}
	if got := srv.HTTPServer("").ReadTimeout; got != requestTime || got > time.Minute {
		t.Errorf("a request has %v to arrive", got)
	}
	h := httptest.NewUnstartedServer(srv)
	h.Config.ReadTimeout = 200 * time.Millisecond
	h.Start()
	t.Cleanup(h.Close)

	// put promises four bytes, sends them after the wait, and returns the status line.
	put := func(authorization string, wait time.Duration) string {
		c, err := net.Dial("tcp", h.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		io.WriteString(c, "PUT /a HTTP/1.1\r\nHost: backup.example.org\r\n"+authorization+"Content-Length: 4\r\n\r\n")
		if wait > 0 {
			time.Sleep(wait)
			io.WriteString(c, "body")
		}
		line, _ := bufio.NewReader(c).ReadString('\n')
		return strings.TrimSpace(line)
	}
	begin := time.Now()
	if got := put("", 0); got != "HTTP/1.1 401 Unauthorized" {
		t.Errorf("without a password: %q", got)
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Errorf("without a password the connection was held %v", took)
	}
	authorization := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("alex:"+password)) + "\r\n"
	if got := put(authorization, time.Second); got != "HTTP/1.1 201 Created" {
		t.Errorf("a slow upload with a password: %q", got)
	}
}

func TestPropfind(t *testing.T) {
	s := start(t)
	s.want(201, "alex", "PUT", "/a", "123")
	var got struct {
		Responses []struct {
			Href   string    `xml:"DAV: href"`
			Length string    `xml:"DAV: propstat>prop>getcontentlength"`
			Folder *struct{} `xml:"DAV: propstat>prop>resourcetype>collection"`
		} `xml:"DAV: response"`
	}
	if err := xml.Unmarshal([]byte(s.want(207, "alex", "PROPFIND", "/", "", "Depth", "1")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Responses) != 2 || got.Responses[0].Href != "/" || got.Responses[0].Folder == nil ||
		got.Responses[1].Href != "/a" || got.Responses[1].Length != "3" || got.Responses[1].Folder != nil {
		t.Errorf("got %+v", got.Responses)
	}
	s.want(404, "alex", "PROPFIND", "/b", "", "Depth", "0")
}

func TestRefusals(t *testing.T) {
	s := start(t)
	s.want(413, "alex", "PUT", "/a", strings.Repeat("x", 1<<10+1))
	s.want(403, "alex", "PUT", "/folder/a", "x")
	s.want(403, "alex", "MKCOL", "/folder", "")
	s.want(405, "alex", "MKCOL", "/", "")
	s.want(405, "alex", "POST", "/a", "x")
	s.want(201, "alex", "PUT", "/a", "x")
	s.want(403, "alex", "MOVE", "/a", "", "Destination", "/../../sam/a/b")
	s.want(400, "alex", "MOVE", "/a", "")
	s.want(400, "alex", "PUT", "/a", "x", "Content-Range", "bytes 0-0/2")
}
