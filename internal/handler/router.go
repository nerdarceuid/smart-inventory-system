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
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

// RouterConfig groups dependencies required to mount HTTP routes.
type RouterConfig struct {
	Logger       *slog.Logger
	StaticDir    string
	CSRFAuthKey  []byte
	CookieSecure bool
	AuthVerifier middleware.AuthVerifier
	Health       *HealthHandler
	Home         *HomeHandler
	Auth         *AuthHandler
	Users        *UserHandler
	Products     *ProductHandler
	Suppliers    *SupplierHandler
	Locations    *LocationHandler
	Stock        *StockHandler
	Alerts       *AlertHandler
	Events       *EventsHandler
	Exports      *ExportHandler
}

// NewRouter wires middleware, static asset serving, health probes, auth, and protected routes.
func NewRouter(cfg RouterConfig) http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.SecurityHeaders)
	r.Use(middleware.Recoverer(cfg.Logger))
	r.Use(middleware.RequestLogger(cfg.Logger))

	r.Get("/health", cfg.Health.Check)

	fileServer := http.StripPrefix("/static/", http.FileServer(noDirFS{fs: os.DirFS(cfg.StaticDir)}))
	r.Handle("/static/*", fileServer)

	r.Group(func(web chi.Router) {
		web.Use(middleware.CSRF(cfg.CSRFAuthKey, cfg.CookieSecure))

		web.Get("/login", cfg.Auth.LoginPage)
		web.Post("/login", cfg.Auth.Login)

		web.Group(func(authed chi.Router) {
			authed.Use(middleware.RequireAuth(cfg.AuthVerifier, cfg.CookieSecure))

			authed.Get("/", cfg.Home.Index)
			authed.Get("/status", cfg.Home.Status)
			authed.Post("/logout", cfg.Auth.Logout)

			authed.Get("/products", cfg.Products.Index)
			authed.Get("/scanner/lookup", cfg.Products.ScannerLookup)
			authed.Get("/suppliers", cfg.Suppliers.Index)
			authed.Get("/locations", cfg.Locations.Index)
			authed.Get("/ledger", cfg.Stock.Index)
			if cfg.Alerts != nil {
				authed.Get("/alerts", cfg.Alerts.Index)
			}
			authed.Get("/events", cfg.Events.Stream)
			if cfg.Exports != nil {
				authed.Post("/ledger/export", cfg.Exports.Create)
				authed.Get("/exports/{id}", cfg.Exports.Status)
				authed.Get("/exports/{id}/download", cfg.Exports.Download)
			}

			authed.Group(func(staffOrAdmin chi.Router) {
				staffOrAdmin.Use(middleware.RequireRole(store.UsersRoleADMIN, store.UsersRoleSTAFF))

				staffOrAdmin.Post("/products", cfg.Products.Create)
				staffOrAdmin.Post("/products/{id}", cfg.Products.Update)
				staffOrAdmin.Post("/products/{id}/stock", cfg.Stock.Adjust)
				staffOrAdmin.Post("/suppliers", cfg.Suppliers.Create)
				staffOrAdmin.Post("/suppliers/{id}", cfg.Suppliers.Update)
				staffOrAdmin.Post("/locations", cfg.Locations.Create)
				staffOrAdmin.Post("/locations/{id}", cfg.Locations.Update)
				if cfg.Alerts != nil {
					staffOrAdmin.Post("/alerts/{id}/acknowledge", cfg.Alerts.Acknowledge)
					staffOrAdmin.Post("/alerts/{id}/resolve", cfg.Alerts.Resolve)
				}
			})

			authed.Group(func(admin chi.Router) {
				admin.Use(middleware.RequireRole(store.UsersRoleADMIN))

				admin.Get("/users", cfg.Users.Index)
				admin.Post("/users", cfg.Users.Create)
				admin.Post("/users/{id}/role", cfg.Users.UpdateRoleStatus)
				admin.Post("/users/{id}/password", cfg.Users.ResetPassword)
				admin.Post("/ledger/{id}/void", cfg.Stock.Void)
			})
		})
	})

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
