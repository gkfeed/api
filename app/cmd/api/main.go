package main

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"gkfeed/api/internal/auth"
	"gkfeed/api/internal/config"
	"gkfeed/api/internal/db"
	"gkfeed/api/internal/handlers"
	"gkfeed/api/internal/library"
	"gkfeed/api/internal/services"
	storage "gkfeed/api/internal/storage/postgres"

	_ "gkfeed/api/cmd/api/docs"

	"github.com/gorilla/mux"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/rs/cors"
	httpSwagger "github.com/swaggo/http-swagger/v2"
)

//go:embed test_passkey.html
var testPasskeyHTML string

// @title           GKFeed API
// @version         2.0
// @description     Feed API with Basic, Bearer and cookie authentication. A nonempty Authorization header takes precedence over the cookie. Cookie mutations require an allowed Origin; v2 login/logout always require it. GET /api/v2/me accepts only the cookie.

// @contact.name   GKFeed
// @contact.url    https://github.com/gkfeed/api-go

// @securityDefinitions.basic  BasicAuth

// @securityDefinitions.apikey BearerAuth
// @in                         header
// @name                       Authorization
// @description                Send Authorization: Bearer <access-token>.

// @securityDefinitions.apikey BrowserSession
// @in                         header
// @name                       Cookie
// @description                Browser-managed gkfeed.session=<session-id> cookie. HttpOnly, Secure, SameSite=Lax, Path=/, no Domain. Swagger 2.0 represents it as a header; browsers cannot set Cookie manually in Swagger UI.

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	configuration, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	database, err := sql.Open("pgx", configuration.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	database.SetMaxOpenConns(10)
	defer database.Close()
	startupCtx, cancelStartup := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelStartup()
	if err := database.PingContext(startupCtx); err != nil {
		return fmt.Errorf("connect database: %w", err)
	}

	if err := storage.CheckSchema(startupCtx, database); err != nil {
		return err
	}
	if err := db.NewBrowserSessionRepository(database).CheckBrowserSessionSchema(startupCtx); err != nil {
		return err
	}

	server := &http.Server{
		Addr:              configuration.Address,
		Handler:           newHandler(configuration, database),
		ReadHeaderTimeout: configuration.ReadHeaderTimeout,
	}
	log.Printf("listening on %s", configuration.Address)

	serverErrors := make(chan error, 1)
	go func() { serverErrors <- server.ListenAndServe() }()
	shutdownSignal, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	select {
	case err := <-serverErrors:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	case <-shutdownSignal.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown HTTP server: %w", err)
		}
		if err := <-serverErrors; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve HTTP during shutdown: %w", err)
		}
		return nil
	}
}

func buildLibraryHandler(database *sql.DB, configuration config.Config) *handlers.LibraryHandler {
	feeds := storage.NewFeedRepository(database)
	items := storage.NewItemRepository(database)
	return handlers.NewLibraryHandler(feeds, items, services.FeedResolver{}, services.NewFeedCreator(configuration.OpenRouterAPIKey))
}

func newHandler(configuration config.Config, database *sql.DB) http.Handler {
	var libraryHandler *handlers.LibraryHandler
	if database != nil {
		libraryHandler = buildLibraryHandler(database, configuration)
	} else {
		libraryHandler = handlers.NewLibraryHandler(unavailableFeeds{}, unavailableItems{}, services.FeedResolver{}, services.NewFeedCreator(configuration.OpenRouterAPIKey))
	}
	return newHandlerWithLibrary(configuration, database, libraryHandler)
}

// newHandlerWithLibrary builds the HTTP surface around an already constructed
// library handler. Tests replace the handler to substitute external services
// while keeping routing, authentication and transport behavior real.
func newHandlerWithLibrary(configuration config.Config, database *sql.DB, libraryHandler *handlers.LibraryHandler) http.Handler {
	router := mux.NewRouter()
	sessions := auth.NewSessionStore(configuration.EffectiveAccessTokenTTL())
	users := db.NewUserRepository(database)
	credentials := db.NewCredentialRepository(database)
	refreshTokens := db.NewRefreshTokenRepository(database)
	browserSessions := auth.NewBrowserSessionStore(configuration.AllowedOrigins, db.NewBrowserSessionRepository(database))
	passwords := auth.NewPasswordAuthenticator(users)
	legacyAuthenticate := passwords.Authenticate(sessions)
	authenticate := func(handler http.HandlerFunc) http.HandlerFunc {
		return browserSessions.WithFallback(handler, legacyAuthenticate(handler))
	}

	router.PathPrefix("/api/swagger/").Handler(httpSwagger.Handler(
		httpSwagger.URL("doc.json"),
	))

	router.HandleFunc("/test_passkey", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(testPasskeyHTML))
	}).Methods(http.MethodGet)

	api := router.PathPrefix("/api/v1").Subrouter()
	api.HandleFunc("/list", authenticate(libraryHandler.HandleListOfFeeds)).Methods(http.MethodGet)
	api.HandleFunc("/feed_types", handlers.HandleListFeedTypes).Methods(http.MethodGet)
	api.HandleFunc("/feed", authenticate(libraryHandler.HandleRSSFeed)).Methods(http.MethodGet)
	api.HandleFunc("/add", authenticate(libraryHandler.HandleAddFeed)).Methods(http.MethodPost)
	api.HandleFunc("/delete", authenticate(libraryHandler.HandleDeleteFeed)).Methods(http.MethodDelete)
	api.HandleFunc("/add_lazy", authenticate(libraryHandler.HandleAddFeedByURL)).Methods(http.MethodPost)
	api.HandleFunc("/add_deleted_items", authenticate(libraryHandler.HandleAddDeletedItems)).Methods(http.MethodPost)
	api.HandleFunc("/item", authenticate(libraryHandler.HandleGetItemByID)).Methods(http.MethodGet)
	api.HandleFunc("/get_items", authenticate(libraryHandler.HandleGetItems)).Methods(http.MethodGet)
	api.HandleFunc("/shares", authenticate(libraryHandler.HandleShareItem)).Methods(http.MethodPost)
	api.HandleFunc("/items/{id}", authenticate(libraryHandler.HandleDeleteItem)).Methods(http.MethodDelete)

	syncHandler := libraryHandler.SyncHandler(configuration.SyncCursorSecret)
	v2 := router.PathPrefix("/api/v2").Subrouter()
	keys := handlers.MCPKeys{DB: database}
	v2.HandleFunc("/mcp-keys", browserSessions.Authenticate(keys.Manage)).Methods("GET", "POST")
	v2.HandleFunc("/mcp-keys/{key}", browserSessions.Authenticate(keys.Manage)).Methods("PATCH", "DELETE")
	router.Handle("/mcp", keys.Endpoint(libraryHandler, configuration.AllowedOrigins))
	v2.HandleFunc("/feeds", authenticate(libraryHandler.HandleListResourceFeeds)).Methods(http.MethodGet)
	v2.HandleFunc("/feeds", authenticate(libraryHandler.HandleCreateFeed)).Methods(http.MethodPost)
	v2.HandleFunc("/feeds/{id}", authenticate(libraryHandler.HandleGetFeed)).Methods(http.MethodGet)
	v2.HandleFunc("/feeds/{id}", authenticate(libraryHandler.HandleRenameFeed)).Methods(http.MethodPatch)
	v2.HandleFunc("/feeds/{id}", authenticate(libraryHandler.HandleDeleteFeedByID)).Methods(http.MethodDelete)
	v2.HandleFunc("/items", authenticate(libraryHandler.HandleGetResourceItems)).Methods(http.MethodGet)
	v2.HandleFunc("/items/sync", authenticate(syncHandler.HandleItems)).Methods(http.MethodGet)
	v2.HandleFunc("/items/changes", authenticate(syncHandler.HandleChanges)).Methods(http.MethodGet)
	v2.HandleFunc("/items/{id}", authenticate(libraryHandler.HandleGetItemByPathID)).Methods(http.MethodGet)
	v2.HandleFunc("/items/{id}", authenticate(libraryHandler.HandleDeleteResourceItem)).Methods(http.MethodDelete)

	authRouter := api.PathPrefix("/auth").Subrouter()
	authRouter.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			next.ServeHTTP(w, r)
		})
	})
	authRouter.HandleFunc("/me", authenticate(handlers.HandleMe)).Methods(http.MethodGet)

	webAuthnService, _ := auth.NewWebAuthnService(configuration, users, credentials)
	authHandler := handlers.NewAuthHandler(configuration, webAuthnService, sessions, passwords, browserSessions, refreshTokens, credentials)
	authRouter.HandleFunc("/login", authHandler.Login).Methods(http.MethodPost)
	authRouter.HandleFunc("/refresh", authHandler.Refresh).Methods(http.MethodPost)
	authRouter.HandleFunc("/logout", authHandler.Logout).Methods(http.MethodPost)
	authRouter.HandleFunc("/logout-all", authenticate(authHandler.LogoutAll)).Methods(http.MethodPost)

	if webAuthnService != nil {
		authRouter.HandleFunc("/register/begin", authenticate(authHandler.BeginRegistration)).Methods(http.MethodPost)
		authRouter.HandleFunc("/register/finish", authenticate(authHandler.FinishRegistration)).Methods(http.MethodPost)
		authRouter.HandleFunc("/login/begin", authHandler.BeginLogin).Methods(http.MethodPost)
		authRouter.HandleFunc("/login/finish", authHandler.FinishLogin).Methods(http.MethodPost)
		authRouter.HandleFunc("/credentials", authenticate(authHandler.ListCredentials)).Methods(http.MethodGet)
		authRouter.HandleFunc("/credentials/{id}", authenticate(authHandler.DeleteCredential)).Methods(http.MethodDelete)
	}

	v2.HandleFunc("/sessions", browserSessions.RequireOrigin(authHandler.CreateBrowserSession)).Methods(http.MethodPost)
	v2.HandleFunc("/me", browserSessions.Authenticate(authHandler.BrowserMe)).Methods(http.MethodGet)
	v2.HandleFunc("/sessions/current", browserSessions.RequireOrigin(authHandler.DeleteBrowserSession)).Methods(http.MethodDelete)
	v2.HandleFunc("/sessions/passkey/begin", browserSessions.RequireOrigin(authHandler.BeginBrowserLogin)).Methods(http.MethodPost)
	v2.HandleFunc("/sessions/passkey/finish", browserSessions.RequireOrigin(authHandler.FinishBrowserLogin)).Methods(http.MethodPost)

	// Explicit path fallbacks preserve 405 after later routes are registered.
	// Gorilla mux subrouter matching can otherwise discard a method mismatch.
	for _, path := range []string{
		"/feeds", "/feeds/{id}", "/items", "/items/sync", "/items/changes", "/items/{id}",
		"/sessions", "/me", "/sessions/current", "/sessions/passkey/begin", "/sessions/passkey/finish",
	} {
		v2.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		})
	}

	corsHandler := cors.New(cors.Options{
		AllowedOrigins:   configuration.AllowedOrigins,
		AllowedHeaders:   []string{"*"},
		AllowedMethods:   []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPatch, http.MethodDelete},
		AllowCredentials: true,
	}).Handler(resourceErrors(router))

	return corsHandler
}

type unavailableFeeds struct{}

func (unavailableFeeds) List(context.Context, int) ([]library.Feed, error) {
	return nil, errors.New("library storage is unavailable")
}
func (unavailableFeeds) Add(context.Context, int, library.CreateFeedInput) (library.AddFeedResult, error) {
	return library.AddFeedResult{}, errors.New("library storage is unavailable")
}
func (unavailableFeeds) AddBatch(context.Context, int, []library.CreateFeedInput) ([]library.AddFeedResult, error) {
	return nil, errors.New("library storage is unavailable")
}
func (unavailableFeeds) Update(context.Context, int, library.FeedPlan) ([]library.Feed, error) {
	return nil, errors.New("library storage is unavailable")
}
func (unavailableFeeds) Delete(context.Context, int, int) error {
	return errors.New("library storage is unavailable")
}

type unavailableItems struct{}

func (unavailableItems) Get(context.Context, int, int) (library.ItemDetails, error) {
	return library.ItemDetails{}, errors.New("library storage is unavailable")
}
func (unavailableItems) List(context.Context, int) ([]library.Item, error) {
	return nil, errors.New("library storage is unavailable")
}
func (unavailableItems) ListPage(context.Context, int, int, *int, int) ([]library.Item, error) {
	return nil, errors.New("library storage is unavailable")
}
func (unavailableItems) ListSummaryPage(context.Context, int, int, *int, int) ([]library.ItemSummary, error) {
	return nil, errors.New("library storage is unavailable")
}
func (unavailableItems) Share(context.Context, int, library.ShareInput) (library.ShareResult, error) {
	return library.ShareResult{}, errors.New("library storage is unavailable")
}
func (unavailableItems) Delete(context.Context, int, int) error {
	return errors.New("library storage is unavailable")
}

func (unavailableFeeds) Get(context.Context, int, int) (library.Feed, error) {
	return library.Feed{}, errors.New("library storage is unavailable")
}
func (unavailableItems) SyncPage(context.Context, int, int, int, int64, int) (library.SyncPage, error) {
	return library.SyncPage{}, errors.New("library storage is unavailable")
}
func (unavailableItems) Changes(context.Context, int, int64, int) (library.ChangesPage, error) {
	return library.ChangesPage{}, errors.New("library storage is unavailable")
}
