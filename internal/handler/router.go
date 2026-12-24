package handler

import (
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
)

// NewRouter wires middleware, static asset serving, health probes, and page routes.
func NewRouter(logger *slog.Logger, staticDir string, health *HealthHandler, home *HomeHandler) http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer(logger))
	r.Use(middleware.RequestLogger(logger))

	r.Get("/health", health.Check)
	r.Get("/", home.Index)
	r.Get("/status", home.Status)

	fileServer := http.StripPrefix("/static/", http.FileServer(noDirFS{fs: os.DirFS(staticDir)}))
	r.Handle("/static/*", fileServer)

	return r
}

type noDirFS struct {
	fs fs.FS
}

func (n noDirFS) Open(name string) (http.File, error) {
	cleaned := strings.TrimPrefix(path.Clean("/"+name), "/")
	if cleaned == "" || cleaned == "." {
		return nil, os.ErrNotExist
	}
	f, err := http.FS(n.fs).Open(cleaned)
	if err != nil {
		return nil, err
	}
	stat, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if stat.IsDir() {
		_ = f.Close()
		return nil, os.ErrNotExist
	}
	return f, nil
}
