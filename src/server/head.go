package server

import (
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/apimgr/cairnbin/src/common/httputil"
	"github.com/go-chi/chi/v5"
)

type headResponseWriter struct {
	header http.Header
	status int
	size   int64
}

func newHeadResponseWriter() *headResponseWriter {
	return &headResponseWriter{header: make(http.Header)}
}

func (w *headResponseWriter) Header() http.Header {
	return w.header
}

func (w *headResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *headResponseWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.size += int64(len(body))
	return len(body), nil
}

func (w *headResponseWriter) ReadFrom(source io.Reader) (int64, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := io.Copy(io.Discard, source)
	w.size += n
	return n, err
}

func (w *headResponseWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
}

func (w *headResponseWriter) send(target http.ResponseWriter) {
	for name, values := range w.header {
		if strings.EqualFold(name, "Set-Cookie") || strings.EqualFold(name, "Clear-Site-Data") || strings.EqualFold(name, "Transfer-Encoding") {
			continue
		}
		target.Header()[name] = append([]string(nil), values...)
	}
	if w.size > 0 && target.Header().Get("Content-Length") == "" && w.status != http.StatusNoContent && w.status != http.StatusNotModified {
		target.Header().Set("Content-Length", strconv.FormatInt(w.size, 10))
	}
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	target.Header().Del("Set-Cookie")
	target.Header().Del("Clear-Site-Data")
	target.WriteHeader(status)
}

func headRequestMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		headRequest := r.Clone(httputil.WithHeadRequest(r.Context()))
		headRequest.Method = http.MethodGet
		recorder := newHeadResponseWriter()
		next.ServeHTTP(recorder, headRequest)
		recorder.send(w)
	})
}

func (s *Server) allowedMethods(path string) []string {
	methods := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace}
	allowed := make([]string, 0, len(methods))
	for _, method := range methods {
		if s.router.Match(chi.NewRouteContext(), method, path) {
			allowed = append(allowed, method)
		}
	}
	if s.router.Match(chi.NewRouteContext(), http.MethodGet, path) && !containsMethod(allowed, http.MethodHead) {
		for i, method := range allowed {
			if method == http.MethodPost {
				allowed = append(allowed[:i], append([]string{http.MethodHead}, allowed[i:]...)...)
				return allowed
			}
		}
		allowed = append(allowed, http.MethodHead)
	}
	return allowed
}

func containsMethod(methods []string, method string) bool {
	for _, candidate := range methods {
		if candidate == method {
			return true
		}
	}
	return false
}
