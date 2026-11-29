package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/wofagh/djhaibao/internal/server"
)

func main() {
	configPath := flag.String("config", "config.json", "configuration file")
	flag.Parse()
	b, err := os.ReadFile(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	var cfg server.Config
	if err = json.Unmarshal(b, &cfg); err != nil {
		log.Fatal(err)
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8096"
	}
	password := os.Getenv("DJHAIBAO_PASSWORD")
	if len(password) < 12 {
		log.Fatal("DJHAIBAO_PASSWORD must contain at least 12 characters")
	}
	app, err := server.New(cfg, password)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Addr: cfg.Listen, Handler: app, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 20}
	fmt.Printf("djhaibao listening on %s\n", cfg.Listen)
	log.Fatal(srv.ListenAndServe())
}
