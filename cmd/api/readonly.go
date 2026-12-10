package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/Neratus/geoguide/internal/delivery"
	"github.com/Neratus/geoguide/internal/delivery/middleware"
	city "github.com/Neratus/geoguide/internal/repository/city"
	"github.com/Neratus/geoguide/internal/repository/config"
	country "github.com/Neratus/geoguide/internal/repository/country"
	place "github.com/Neratus/geoguide/internal/repository/place"
	static "github.com/Neratus/geoguide/internal/repository/static"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// This startup path never constructs authentication, sessions, queues, workers,
// migration, seed or bucket-creation services.
func runReadOnly(ctx context.Context, cfg *config.Config) error {
	if cfg.Database.PrimaryType != "postgres" {
		return fmt.Errorf("read-only mode requires PostgreSQL")
	}
	db, err := sql.Open("pgx", cfg.PostgresConnString())
	if err != nil {
		return err
	}
	defer db.Close()
	startup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err = checkReadOnlyRole(startup, db); err != nil {
		return err
	}
	co, err := country.NewPostgresCountryRepo(cfg)
	if err != nil {
		return err
	}
	defer co.Close()
	ci, err := city.NewPostgresCityRepo(cfg)
	if err != nil {
		return err
	}
	defer ci.Close()
	pl, err := place.NewPostgresPlaceRepo(cfg)
	if err != nil {
		return err
	}
	defer pl.Close()
	mc, err := minio.New(cfg.Database.Minio.Endpoint, &minio.Options{Creds: credentials.NewStaticV4(cfg.Database.Minio.AccessKey, cfg.Database.Minio.SecretKey, ""), Secure: cfg.Database.Minio.UseSSL})
	if err != nil {
		return err
	}
	st, err := static.NewPostgresStaticRepo(cfg, mc)
	if err != nil {
		return err
	}
	defer st.Close()
	router := delivery.NewReadOnlyRouter(co, ci, pl, st, func(ctx context.Context) error { return checkReadOnlyRole(ctx, db) })
	srv := &http.Server{Addr: ":8080", Handler: delivery.WithInstance(middleware.YAMLResponseMiddleware(router), "ro"), ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	stopped, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	case <-stopped.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

func checkReadOnlyRole(ctx context.Context, db *sql.DB) error {
	var safe bool
	err := db.QueryRowContext(ctx, `SELECT current_setting('transaction_read_only') = 'on'
 AND NOT (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls)
 AND NOT EXISTS (SELECT 1 FROM pg_auth_members WHERE member=pg_roles.oid)
 AND NOT has_schema_privilege(current_user,'public','CREATE')
 AND NOT has_database_privilege(current_user,current_database(),'CREATE,TEMP')
 AND NOT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
  WHERE n.nspname='public' AND c.relkind IN ('r','p','v','m','f')
  AND (c.relowner=pg_roles.oid OR has_table_privilege(current_user,c.oid,'INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')))
 AND NOT has_table_privilege(current_user,'public."User"','SELECT')
 AND has_table_privilege(current_user,'public."Country"','SELECT')
 FROM pg_roles WHERE rolname=current_user`).Scan(&safe)
	if err != nil {
		return fmt.Errorf("read-only database role check failed: %w", err)
	}
	if !safe {
		return fmt.Errorf("database role is not restricted for read-only mode")
	}
	return nil
}
