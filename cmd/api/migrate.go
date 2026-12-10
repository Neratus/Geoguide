package main

import (
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Neratus/geoguide/internal/repository/config"
	"github.com/gocql/gocql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func runMigrationsOnly(cfg *config.Config) error {
	switch cfg.Database.PrimaryType {
	case "postgres":
		return migratePostgres(cfg)
	case "cassandra":
		return migrateCassandra(cfg)
	default:
		return fmt.Errorf("unsupported primary_type: %s", cfg.Database.PrimaryType)
	}
}

func migratePostgres(cfg *config.Config) error {
	db, err := sql.Open("pgx", cfg.PostgresConnString())
	if err != nil {
		return fmt.Errorf("open postgres: %w", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		return fmt.Errorf("connect to postgres: %w", err)
	}

	if err := goose.Up(db, "migrations"); err != nil {
		return fmt.Errorf("postgres migrations failed: %w", err)
	}

	slog.Info("PostgreSQL migrations applied")

	return nil
}

func newCassandraCluster(
	cfg *config.Config,
	keyspace string,
) *gocql.ClusterConfig {
	cluster := gocql.NewCluster(cfg.Database.Cassandra.Hosts...)

	cluster.Keyspace = keyspace
	cluster.Consistency = gocql.ParseConsistency(cfg.Database.Cassandra.Consistency)

	cluster.Timeout = 10 * time.Second
	cluster.ConnectTimeout = 10 * time.Second

	if cfg.Database.Cassandra.Username != "" {
		cluster.Authenticator = gocql.PasswordAuthenticator{
			Username: cfg.Database.Cassandra.Username,
			Password: cfg.Database.Cassandra.Password,
		}
	}

	return cluster
}

func migrateCassandra(cfg *config.Config) error {
	keyspace := cfg.Database.Cassandra.Keyspace

	validKeyspace := regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
	if !validKeyspace.MatchString(keyspace) {
		return fmt.Errorf("invalid Cassandra keyspace name")
	}

	cluster := newCassandraCluster(cfg, "")
	session, err := cluster.CreateSession()
	if err != nil {
		return fmt.Errorf("connect to Cassandra: %w", err)
	}
	defer session.Close()

	createKeyspace := fmt.Sprintf(
		`CREATE KEYSPACE IF NOT EXISTS %s
         WITH replication = {
             'class': 'SimpleStrategy',
             'replication_factor': 1
         }`,
		keyspace,
	)

	if err := session.Query(createKeyspace).Exec(); err != nil {
		return fmt.Errorf("create Cassandra keyspace: %w", err)
	}

	clusterWithKeyspace := newCassandraCluster(cfg, keyspace)

	keyspaceSession, err := clusterWithKeyspace.CreateSession()
	if err != nil {
		return fmt.Errorf("connect to Cassandra keyspace: %w", err)
	}
	defer keyspaceSession.Close()

	files, err := os.ReadDir("migrations_cassandra")
	if err != nil {
		return fmt.Errorf("read Cassandra migrations: %w", err)
	}

	for _, file := range files {
		if file.IsDir() ||
			!strings.HasSuffix(file.Name(), ".cql") {
			continue
		}

		path := filepath.Join("migrations_cassandra", file.Name())

		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", file.Name(), err)
		}

		for _, query := range strings.Split(string(content), ";") {
			query = strings.TrimSpace(query)

			if query == "" ||
				strings.HasPrefix(strings.ToUpper(query), "USE ") {
				continue
			}

			if err := keyspaceSession.Query(query).Exec(); err != nil {
				if !strings.Contains(strings.ToLower(err.Error()), "already exists") {
					return fmt.Errorf(
						"apply Cassandra migration %s: %w",
						file.Name(),
						err,
					)
				}
			}
		}

		slog.Info("Cassandra migration applied", "file", file.Name())
	}

	slog.Info("Cassandra schema applied")

	return nil
}
