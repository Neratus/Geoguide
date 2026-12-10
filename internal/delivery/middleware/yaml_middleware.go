package middleware

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type capturedResponse struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (r *capturedResponse) Header() http.Header {
	return r.header
}

func (r *capturedResponse) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *capturedResponse) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(data)
}

func YAMLResponseMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := req.URL.Path

		slog.Info(
			"YAML MIDDLEWARE ENTERED",
			"path", req.URL.Path,
			"accept", req.Header.Get("Accept"),
		)

		if !strings.HasPrefix(path, "/api/v1/") ||
			strings.HasPrefix(path, "/api/v1/docs") ||
			req.Method == http.MethodHead {
			next.ServeHTTP(w, req)
			return
		}

		accept := req.Header.Get("Accept")
		if strings.Contains(accept, "application/json") &&
			!strings.Contains(accept, "application/yaml") {
			next.ServeHTTP(w, req)
			return
		}

		rec := &capturedResponse{
			header: make(http.Header),
		}

		next.ServeHTTP(rec, req)

		slog.Info(
			"YAML middleware response",
			"path", req.URL.Path,
			"accept", req.Header.Get("Accept"),
			"content_type", rec.header.Get("Content-Type"),
			"status", rec.status,
		)

		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}

		body := rec.body.Bytes()
		contentType := rec.header.Get("Content-Type")

		if !strings.Contains(contentType, "application/json") ||
			len(body) == 0 ||
			status == http.StatusNoContent ||
			status == http.StatusNotModified {

			copyResponse(w, rec.header, status, body)
			return
		}

		var data any

		if err := json.Unmarshal(body, &data); err != nil {
			copyResponse(w, rec.header, status, body)
			return
		}

		yamlBody, err := yaml.Marshal(data)
		if err != nil {
			copyResponse(w, rec.header, status, body)
			return
		}

		for key, values := range rec.header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}

		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(yamlBody)))
		w.Header().Del("ETag")
		w.Header().Add("Vary", "Accept")

		w.WriteHeader(status)
		_, _ = w.Write(yamlBody)
	})
}

func copyResponse(
	w http.ResponseWriter,
	headers http.Header,
	status int,
	body []byte,
) {
	for key, values := range headers {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}

	w.WriteHeader(status)
	_, _ = w.Write(body)
}
