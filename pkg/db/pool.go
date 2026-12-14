package db

import (
	"database/sql"
	"os"
	"strconv"
	"time"
)

type poolSettings struct {
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

// ConfigurePool bounds the pool so a burst in one service cannot take every
// connection the Postgres server allows.
func ConfigurePool(pool *sql.DB) {
	s := poolSettingsFromEnv()
	pool.SetMaxOpenConns(s.MaxOpenConns)
	pool.SetMaxIdleConns(s.MaxIdleConns)
	pool.SetConnMaxLifetime(s.ConnMaxLifetime)
}

func poolSettingsFromEnv() poolSettings {
	return poolSettings{
		MaxOpenConns:    positiveEnv("DB_MAX_OPEN_CONNS", 10, strconv.Atoi),
		MaxIdleConns:    positiveEnv("DB_MAX_IDLE_CONNS", 5, strconv.Atoi),
		ConnMaxLifetime: positiveEnv("DB_CONN_MAX_LIFETIME", 30*time.Minute, time.ParseDuration),
	}
}

func positiveEnv[T int | time.Duration](name string, fallback T, parse func(string) (T, error)) T {
	value, err := parse(os.Getenv(name))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}
