package agent

import (
	"os"
)

// Config holds runtime configuration for the agent engine.
type Config struct {
	OpenAIKey   string
	RedisAddr   string
	PostgresURL string
	Port        string
}

func ConfigFromEnv() Config {
	redisAddr := os.Getenv("REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = "localhost:6379"
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	return Config{
		OpenAIKey:   os.Getenv("OPENAI_API_KEY"),
		RedisAddr:   redisAddr,
		PostgresURL: os.Getenv("DATABASE_URL"),
		Port:        port,
	}
}
