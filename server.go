package jasmine

import (
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"git.sr.ht/~sircmpwn/tokidoki/storage"
	"github.com/1f349/cardcaldav"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
)

type Conf struct {
	Listen     string `json:"listen"`
	DB         string `json:"db"`
	DebugLevel int    `json:"debug,omitempty"`
}

type jasmineHandler struct {
	auth    AuthProvider
	backend caldav.Backend
}

func (j *jasmineHandler) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	principlePath, err := j.auth.CurrentUserPrincipal(req.Context())
	if err != nil {
		http.Error(rw, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}

	var homeSets []webdav.BackendSuppliedHomeSet
	path, err := j.backend.CalendarHomeSetPath(req.Context())
	if err != nil {
		http.Error(rw, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	homeSets = append(homeSets, caldav.NewCalendarHomeSet(path))

	if req.URL.Path == principlePath {
		opts := webdav.ServePrincipalOptions{
			CurrentUserPrincipalPath: principlePath,
			HomeSets:                 homeSets,
			Capabilities: []webdav.Capability{
				caldav.CapabilityCalendar,
			},
		}
		webdav.ServePrincipal(rw, req, &opts)
		return
	}

	if req.URL.Path == "/" {
		http.Error(rw, "Jasmine API Endpoint", http.StatusOK)
		return
	}

	http.NotFound(rw, req)
}

type AuthProvider interface {
	cardcaldav.ProviderMiddleware
	webdav.UserPrincipalBackend
}

type debugResponseWriter struct {
	http.ResponseWriter
	statusCode   int
	output       string
	debugLevel   int
	headerOutput string
}

func (d *debugResponseWriter) Write(b []byte) (int, error) {
	if d.debugLevel > 3 && len(b) > 0 {
		d.output += strconv.Quote(string(b))
	}
	return d.ResponseWriter.Write(b)
}

func (d *debugResponseWriter) WriteHeader(statusCode int) {
	d.statusCode = statusCode
	d.ResponseWriter.WriteHeader(statusCode)
	if d.debugLevel > 3 {
		var sb strings.Builder
		_ = d.Header().Write(&sb)
		d.headerOutput = strconv.Quote(sb.String())
	}
}

type debugReadCloser struct {
	io.ReadCloser
	output     string
	debugLevel int
}

func (d *debugReadCloser) Read(p []byte) (n int, err error) {
	n, err = d.ReadCloser.Read(p)
	if d.debugLevel > 3 && len(p) > 0 && n > 0 {
		d.output += strconv.Quote(string(p[:n]))
	}
	return
}

func NewHttpServer(conf Conf, wd string) *http.Server {
	cardcaldav.SetupLogger(Logger, conf.DebugLevel)
	principle := NewAuth(conf.DB, Logger)

	calStorage, _, err := storage.NewFilesystem(filepath.Join(wd, "storage"), "/calendar/", "/contacts/", principle)
	if err != nil {
		Logger.Fatal("Failed to load storage backend", "err", err)
	}
	calHandler := &caldav.Handler{Backend: calStorage}

	handler := &jasmineHandler{
		auth:    principle,
		backend: calStorage,
	}

	r := http.NewServeMux()
	r.Handle("/", principle.Middleware(handler))
	r.Handle("GET /health", http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		http.Error(rw, "Health OK", http.StatusOK)
	}))
	r.Handle("/.well-known/caldav", principle.Middleware(calHandler))
	r.Handle("/{user}/calendar/", principle.Middleware(calHandler))

	r2 := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		t := time.Now()
		headerOutput := ""
		if conf.DebugLevel > 3 {
			var sb strings.Builder
			_ = req.Header.Write(&sb)
			headerOutput = strconv.Quote(sb.String())
		}
		drc := &debugReadCloser{req.Body, "", conf.DebugLevel}
		req.Body = drc
		drw := &debugResponseWriter{rw, 0, "", conf.DebugLevel, ""}
		r.ServeHTTP(drw, req)
		td := time.Since(t)
		Logger.Debug("Request", "method", req.Method, "url", req.URL.String(), "status", drw.statusCode, "remote", req.RemoteAddr, "dur", td.String(), "reqhead", headerOutput, "reqbody", drc.output, "resphead", drw.headerOutput, "respbody", drw.output)
	})

	return &http.Server{
		Addr:              conf.Listen,
		Handler:           r2,
		ReadTimeout:       time.Minute * 5,
		ReadHeaderTimeout: time.Minute,
		WriteTimeout:      time.Minute * 5,
		IdleTimeout:       time.Minute * 10,
		MaxHeaderBytes:    1024 * 8,
	}
}
