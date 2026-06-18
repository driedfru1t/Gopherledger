package main

import (
	"context"
	"fmt"
	"gopherledger/internal/config"
	"gopherledger/internal/handler"
	"gopherledger/internal/router"
	"gopherledger/internal/service"
	"gopherledger/internal/store"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// @title           Gopherledger API
// @version         1.0
// @description     Сервис системы лояльности "Gopherledger".
// @termsOfService  http://swagger.io/terms/

// @contact.name   API Support
// @contact.url    http://www.swagger.io/support
// @contact.email  support@swagger.io

// @host      localhost:8080
// @BasePath  /

// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Токен авторизации в формате: Bearer <token>
func main() {
	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		log.Fatal("не удалось загрузить конфигурацию")
	}
	store := store.New()
	srv := service.New(store)

	ctx, cancel := context.WithCancel(context.Background())
	go srv.StartAccrualWorker(ctx, cfg.Workers, cfg.Interval)

	h := handler.New(srv)
	r := router.New(h, cfg)
	addr := fmt.Sprintf("%s:%d", cfg.ServerHost, cfg.ServerPort)
	httpSrv := &http.Server{
		Addr:         addr,
		Handler:      r,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		log.Printf("срвер запущен на %s", addr)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("ошибка сервера: %v", err)
		}
	}()

	<-stop

	log.Println("начинается процесс плавной остановки...")
	cancel()
	shCtx, shCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shCancel()

	if err := httpSrv.Shutdown(shCtx); err != nil {
		log.Fatalf("ошибка при принудительной остановке сервера: %v", err)
	}
	log.Println("сервер успешно остановлен")
}
