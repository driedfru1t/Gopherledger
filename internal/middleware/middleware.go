package middleware

import (
	"context"
	"gopherledger/internal/auth"
	"gopherledger/internal/handler"
	"log"
	"net/http"
	"time"
)

func Auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("Authorization")
		userID, err := auth.ValidateToken(token)
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), handler.CtxKeyUserID, userID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

const (
	reset  = "\033[0m"
	red    = "\033[31m"
	green  = "\033[32m"
	yellow = "\033[33m"
	blue   = "\033[34m"
	purple = "\033[35m"
	cyan   = "\033[36m"
	white  = "\033[37m"
)

func getStatusColor(code int) string {
	switch {
	case code >= 500:
		return red
	case code >= 400:
		return yellow
	case code >= 300:
		return cyan
	case code >= 200:
		return green
	default:
		return white
	}
}

func getMethodColor(method string) string {
	switch method {
	case "GET":
		return yellow
	case "POST":
		return blue
	case "PUT", "PATCH":
		return cyan
	case "DELETE":
		return red
	default:
		return white
	}
}

func Logging(logLevel string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()

			recorder := &statusRecorder{
				ResponseWriter: w,
				status:         http.StatusOK,
			}

			next.ServeHTTP(recorder, r)
			duration := time.Since(start)

			codeColor := getStatusColor(recorder.status)
			methodColor := getMethodColor(r.Method)

			log.Printf(
				"%s %s %s %s | %s %3d %s | %v",
				methodColor, r.Method, reset,
				r.URL.Path,
				codeColor, recorder.status, reset,
				duration,
			)

			if logLevel == "debug" {
				log.Printf("[DEBUG] RemoteAddr: %s | User-Agent: %s",
					r.RemoteAddr, r.UserAgent())
			}
		})
	}
}

func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := recover(); err != nil {
				log.Printf("panic перехвачена: %v | Путь: %s", err, r.URL.Path)
				http.Error(w, "Внутренняя ошибка сервера", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}
