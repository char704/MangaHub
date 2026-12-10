package main

import (
	"log"
	"os"

	"github.com/ThanhThien334/MangaHub/internal/client"
	"github.com/ThanhThien334/MangaHub/internal/config"
	"github.com/ThanhThien334/MangaHub/internal/tui"
)

func main() {
	baseURL := os.Getenv("API_URL")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8080"
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	app := tui.NewWithNetwork(client.NewAPIClient(baseURL), cfg.TCPServerAddr, cfg.UDPServerAddr)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
