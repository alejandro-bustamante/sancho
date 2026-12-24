package main

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/api"
	"github.com/alejandro-bustamante/sancho/server/internal/api/controller"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/redact"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	"github.com/alejandro-bustamante/sancho/server/internal/service"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite"
	_ "github.com/golang-migrate/migrate/v4/source/file"
)

func main() {
	if config.LoadErr != nil {
		log.Fatalf("Invalid configuration: %v", config.LoadErr)
	}
	cfg := config.Current
	dbPath := config.DBPath

	if err := os.MkdirAll(filepath.Dir(dbPath), os.ModePerm); err != nil {
		log.Fatalf("No se pudo crear el directorio para la base de datos: %v", err)
	}
	if err := runMigrations(dbPath); err != nil {
		log.Fatalf("Error ejecutando migraciones: %v", err)
	}

	// ------------- BACKEND -------------------
	// Initialize the db
	// Just one connection open for the whole app
	// The goroutines implementation handle concurrency
	// for the connection behind the scenes

	conn, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		log.Fatalf("Error abriendo la base de datos: %v", err)
	}
	defer conn.Close()
	if err := conn.Ping(); err != nil {
		log.Fatalf("Error conectando a la base de datos: %v", err)
	}
	queries := db.New(conn)

	// Inicializar servicios
	fileMangerService := service.NewFileManager(conn, queries)
	indexerService := service.NewIndexer(queries, fileMangerService)
	proxyHandler := controller.NewProxyCORSHandler()
	redactor := redact.New(cfg.Secrets()...)
	ripConfig := service.DefaultRipConfig(redactor)
	// Saved credentials live next to the database (/data in production).
	credentialStore := service.NewCredentialStore(filepath.Join(filepath.Dir(dbPath), "credentials.json"), cfg, ripConfig, redactor)
	accountService := service.NewAccountService(credentialStore, redactor)
	streamripService := service.NewStreamrip(indexerService, fileMangerService, queries, cfg, ripConfig, credentialStore, accountService, redactor)
	thumbnailService := service.NewThumbnailService(queries)
	queue := service.NewQueue(queries, streamripService, indexerService, fileMangerService, accountService, credentialStore, redactor)

	// Inicializar handlers
	downloadHandler := controller.NewMusicHandler(streamripService, indexerService, fileMangerService)
	libraryHandler := controller.NewLibraryHandler(queries, indexerService, fileMangerService, thumbnailService)
	userHandler := controller.NewUserHandler(queries)
	v1Handler := controller.NewV1Handler(streamripService, accountService, queue, cfg.Source, cfg.APIKey != "", config.Version)

	// Configurar router
	router := gin.Default()

	// Library files (album art), the API and, unless SANCHO_WEB=off, the web UI
	api.RegisterRoutes(router, api.Options{
		APIKey:       cfg.APIKey,
		WebEnabled:   cfg.WebEnabled,
		LibraryPath:  config.LibraryPath,
		FrontendPath: config.FrontendPath,
	}, api.Handlers{
		Proxy:   proxyHandler,
		Music:   downloadHandler,
		Library: libraryHandler,
		User:    userHandler,
		V1:      v1Handler,
	})

	// SIGINT/SIGTERM: the HTTP server drains and the worker puts the job in
	// progress back in the queue.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	workerDone := make(chan struct{})
	queue.SetBackground(ctx)
	go func() {
		defer close(workerDone)
		queue.Run(ctx)
	}()
	// Quality of the files that have no record yet: headers only, read only.
	go queue.Backfill(ctx)

	port := config.HttpPort
	srv := &http.Server{Addr: ":" + port, Handler: router}
	serveErr := make(chan error, 1)
	go func() {
		log.Printf("Server running on http://localhost:%s", port)
		serveErr <- srv.ListenAndServe()
	}()
	select {
	case err := <-serveErr:
		log.Fatalf("Could not initialize the server. Error: %v", err)
	case <-ctx.Done():
	}
	log.Printf("Shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP shutdown: %v", err)
	}
	select {
	case <-workerDone:
	case <-time.After(15 * time.Second):
		log.Printf("The download worker did not stop in time")
	}
}

func runMigrations(dbPath string) error {
	dbURL := "file:" + dbPath + "?cache=shared&_fk=1"

	conn, err := sql.Open("sqlite3", dbURL)
	if err != nil {
		return err
	}
	defer conn.Close()

	driver, err := sqlite.WithInstance(conn, &sqlite.Config{})
	if err != nil {
		return err
	}

	// Asume que tus archivos de migración están en ./migrations
	m, err := migrate.NewWithDatabaseInstance(
		"file://migrations",
		"sqlite3", driver)
	if err != nil {
		return err
	}

	// Ejecuta todas las migraciones pendientes
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		return err
	}
	return nil
}
