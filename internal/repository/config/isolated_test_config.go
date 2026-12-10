package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// LoadIsolatedTest is for destructive PostgreSQL/Redis tests, not runtime API configuration.
func LoadIsolatedTest() (*Config, error) {
	if os.Getenv("GEOGUIDE_TEST_ISOLATED") != "1" {
		return nil, errors.New("use disposable PostgreSQL and Redis and set GEOGUIDE_TEST_ISOLATED=1")
	}
	var cfg *Config
	var err error
	if path := os.Getenv("GEOGUIDE_TEST_CONFIG"); path != "" {
		cfg, err = LoadFile(path)
	} else {
		cfg, err = LoadTest()
	}
	if err != nil || cfg == nil {
		return nil, errors.New("could not load isolated test configuration")
	}
	name := cfg.Database.Postgres.DBName
	if name != "geoguide_ci" && name != "geoguide_e2e" && name != "geoguide_test" && !strings.HasPrefix(name, "geoguide_tiopo_") {
		return nil, errors.New("refusing destructive test against non-test database name")
	}
	if cfg.Database.PrimaryType != "postgres" || cfg.Database.CacheType != "redis" {
		return nil, errors.New("expected isolated PostgreSQL and Redis")
	}
	if name == "geoguide_ci" {
		pg, redis, s3 := cfg.Database.Postgres, cfg.Database.Redis, cfg.Database.Minio
		if pg.Host != "127.0.0.1" || redis.Host != "127.0.0.1" ||
			pg.User != "ci_user" || redis.Password != "" || redis.DB != 0 || pg.Password == "" || pg.Password != os.Getenv("DB_PASSWORD") ||
			fmt.Sprint(pg.Port) != os.Getenv("DB_PORT") || fmt.Sprint(redis.Port) != os.Getenv("REDIS_PORT") ||
			s3.Endpoint != os.Getenv("S3_ENDPOINT") || s3.AccessKey != os.Getenv("S3_ACCESS_KEY") || s3.SecretKey != os.Getenv("S3_SECRET_KEY") {
			return nil, errors.New("CI integration configuration does not match disposable endpoints")
		}
	}

	return cfg, nil
}
