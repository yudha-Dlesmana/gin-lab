package main

import (
	"context"
	"errors"
	"gin-boilerplate/internal/app"
	"gin-boilerplate/internal/config"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// @title						Gin Boilerplate API
// @version						0.1
// @description					...
// @host						localhost:4000
// @BasePath					/
// @securityDefinitions
func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal("startup failed: ", err)
	}
	startupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	a, err := app.New(startupCtx, cfg)
	if err != nil {
		log.Fatal("init app: ", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		if err := a.Run(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal("server: ", err)
		}
	}()
	log.Printf("listening on %s", cfg.App.Addr())

	<-ctx.Done()
	log.Println("shutting down")

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()

	if err := a.Shutdown(shutdownCtx); err != nil {
		log.Fatal("shutdown: ", err)
	}

}
