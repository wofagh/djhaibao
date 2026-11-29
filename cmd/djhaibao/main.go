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
	"github.com/wofagh/djhaibao/internal/setup"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "setup" {
		if err := setup.Run(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	configPath := flag.String("config", "config.json", "configuration file")
	secretsPath := flag.String("secrets", "", "root-readable JSON environment variables")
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
	if *secretsPath != "" {
		b, err := os.ReadFile(*secretsPath)
		if err != nil {
			log.Fatal(err)
		}
		var secrets map[string]string
		if err = json.Unmarshal(b, &secrets); err != nil {
			log.Fatal("invalid secret file")
		}
		for k, v := range secrets {
			if err = os.Setenv(k, v); err != nil {
				log.Fatal("invalid secret name")
			}
		}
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
	if cfg.TLSCert != "" || cfg.TLSKey != "" {
		if cfg.TLSCert == "" || cfg.TLSKey == "" {
			log.Fatal("both TLS certificate and key are required")
		}
		log.Fatal(srv.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey))
	}
	log.Fatal(srv.ListenAndServe())
}
