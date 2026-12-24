// Package dav answers the part of WebDAV (RFC 4918) that backing up a file needs: a user's files
// in one flat folder at the root.
package dav

import (
	"cmp"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/kageroumado/piru-backup/internal/store"
)

const (
	healthPath = "/.health"
	methods    = "OPTIONS, GET, HEAD, PUT, DELETE, MOVE, PROPFIND, MKCOL"
)

// requestTime is how long a request has to arrive, body included. It bounds what a caller without
// a password can hold a connection for.
const requestTime = 30 * time.Second

type Server struct {
	Store *store.Store
	Log   *slog.Logger
	// UploadTime is how long a body sent with a password has to arrive. Zero is an hour, which
	// moves 256 MiB at 75 KB/s.
	UploadTime time.Duration
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path == healthPath && r.Method == http.MethodGet {
		h.Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"service": "piru-backup", "release": Release})
		return
	}
	user, password, ok := r.BasicAuth()
	if ok {
		var err error
		if ok, err = s.Store.Check(user, password); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if !ok {
		h.Set("WWW-Authenticate", `Basic realm="piru-backup", charset="UTF-8"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	file := strings.TrimPrefix(r.URL.Path, "/")
	switch r.Method {
	case http.MethodOptions:
		h.Set("DAV", "1")
		h.Set("Allow", methods)
	case "PROPFIND":
		s.propfind(w, r, user, file)
	case "MKCOL":
		// The root is the only folder, and it is always there.
		if file == "" {
			w.WriteHeader(http.StatusMethodNotAllowed)
		} else {
			w.WriteHeader(http.StatusForbidden)
		}
	case http.MethodGet, http.MethodHead:
		s.get(w, r, user, file)
	case http.MethodPut:
		if r.Header.Get("Content-Range") != "" {
			// A part of a file, which would be stored as the whole of it.
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.ContentLength > s.Store.MaxBytes {
			s.fail(w, r, store.ErrTooLarge)
			return
		}
		http.NewResponseController(w).SetReadDeadline(time.Now().Add(cmp.Or(s.UploadTime, time.Hour)))
		created, err := s.Store.Put(user, file, r.Body)
		s.wrote(w, r, created, err)
	case "MOVE":
		s.move(w, r, user, file)
	case http.MethodDelete:
		if err := s.Store.Delete(user, file); err != nil {
			s.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		h.Set("Allow", methods)
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) wrote(w http.ResponseWriter, r *http.Request, created bool, err error) {
	switch {
	case err != nil:
		s.fail(w, r, err)
	case created:
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, user, file string) {
	if file == "" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	f, info, err := s.Store.Get(user, file)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", info.Tag())
	http.ServeContent(w, r, "", info.Modified, f)
}

// move reads only the path of Destination. A proxy that ends TLS makes its scheme and host differ
// from what this process sees, and a file never leaves its user's folder anyway.
func (s *Server) move(w http.ResponseWriter, r *http.Request, user, file string) {
	to, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || to.Path == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	created, err := s.Store.Move(user, file, strings.TrimPrefix(path.Clean(to.Path), "/"), r.Header.Get("Overwrite") != "F")
	s.wrote(w, r, created, err)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		w.WriteHeader(http.StatusNotFound)
	case errors.Is(err, store.ErrBadName):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, store.ErrTooLarge):
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	case errors.Is(err, store.ErrBusy):
		w.WriteHeader(http.StatusServiceUnavailable)
	case errors.Is(err, store.ErrFull):
		w.WriteHeader(http.StatusInsufficientStorage)
	case errors.Is(err, store.ErrExists):
		w.WriteHeader(http.StatusPreconditionFailed)
	case r.Context().Err() != nil:
		// The caller hung up mid-upload: nothing was stored and nobody is reading.
	default:
		s.Log.Error("request failed", "method", r.Method, "err", err)
		w.WriteHeader(http.StatusInternalServerError)
	}
}

// MARK: PROPFIND

type multistatus struct {
	XMLName   xml.Name   `xml:"D:multistatus"`
	NS        string     `xml:"xmlns:D,attr"`
	Responses []response `xml:"D:response"`
}

type response struct {
	Href   string `xml:"D:href"`
	Prop   prop   `xml:"D:propstat>D:prop"`
	Status string `xml:"D:propstat>D:status"`
}

type prop struct {
	Name     string       `xml:"D:displayname"`
	Type     resourceType `xml:"D:resourcetype"`
	Length   *int64       `xml:"D:getcontentlength,omitempty"`
	Modified string       `xml:"D:getlastmodified,omitempty"`
	Tag      string       `xml:"D:getetag,omitempty"`
}

type resourceType struct {
	Collection *struct{} `xml:"D:collection"`
}

// propfind answers every property it has, whatever the body asked for.
func (s *Server) propfind(w http.ResponseWriter, r *http.Request, user, file string) {
	files, err := s.Store.List(user)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := multistatus{NS: "DAV:"}
	add := func(href string, p prop) {
		out.Responses = append(out.Responses, response{Href: href, Prop: p, Status: "HTTP/1.1 200 OK"})
	}
	if file == "" {
		add("/", prop{Name: user, Type: resourceType{Collection: &struct{}{}}})
	}
	for _, f := range files {
		if f.Name != file && (file != "" || r.Header.Get("Depth") == "0") {
			continue
		}
		add("/"+f.Name, prop{
			Name: f.Name, Length: &f.Size, Modified: f.Modified.UTC().Format(http.TimeFormat), Tag: f.Tag(),
		})
	}
	if len(out.Responses) == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	w.Write([]byte(xml.Header))
	xml.NewEncoder(w).Encode(out)
}

// HTTPServer is s with the timeouts an open port needs. Only an upload sent with a password gets
// longer than requestTime to arrive.
func (s *Server) HTTPServer(addr string) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       requestTime,
		WriteTimeout:      time.Hour,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
	}
}
