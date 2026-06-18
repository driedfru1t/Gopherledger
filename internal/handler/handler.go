package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gopherledger/internal/domain"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

type DomainServ interface {
	RegisterUser(login, password string) (string, error)
	LoginUser(login, password string) (string, error)
	CreateOrder(userID int64, number string) (*domain.Order, error)
	GetUserOrders(userID int64) ([]domain.Order, error)
	GetBalance(userID int64) (domain.Balance, error)
	Withdraw(userID int64, orderNumber string, sum float64) error
	GetWithdrawals(userID int64) ([]domain.Withdrawal, error)
	GetSystemStats() (int, map[string]int, float64, float64, error)
}

type Handler struct {
	svc DomainServ
}

func New(svc DomainServ) *Handler {
	return &Handler{svc: svc}
}

type errorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, userMsg string, internalErr error) {
	if internalErr != nil {
		log.Printf("ошибка code=%s status=%d: %v", code, status, internalErr)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	resp := errorResponse{
		Code:    code,
		Message: userMsg,
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON: %v", err)
	}
}

type authRequest struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

// Register обрабатывает POST /api/user/register.
// @Summary      Регистрация пользователя
// @Description  Регистрирует нового пользователя с логином и паролем и возвращает токен доступа
// @Tags         auth
// @Accept       json
// @Produce      json
// @Param        request body authRequest true "Данные регистрации"
// @Success      200 {object} map[string]string "Успешная регистрация, возвращает токен"
// @Failure      400 {object} errorResponse "Некорректный JSON или пустые поля"
// @Failure      409 {object} errorResponse "Пользователь с таким логином уже существует"
// @Failure      500 {object} errorResponse "Внутренняя ошибка сервера"
// @Router       /api/user/register [post]
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	var req authRequest
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "Некорректный JSON", err)
		return
	}

	if req.Login == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "Логин и пароль обязательны", nil)
		return
	}

	token, err := h.svc.RegisterUser(req.Login, req.Password)
	if err != nil {
		if errors.Is(err, domain.ErrUserExists) {
			writeError(w, http.StatusConflict, "Conflict", err.Error(), err)
			return
		}

		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Ошибка регистрации", err)
		return
	}

	writeJSON(w, 200, map[string]string{
		"token": fmt.Sprintf("%s", token),
	})
	w.WriteHeader(http.StatusCreated)
}

// Login обрабатывает POST /api/user/login.
// @Summary      Аутентификация пользователя
// @Description  Аутентифицирует пользователя по логину и паролю и возвращает токен доступа
// @Tags         auth
// @Accept       json
// @Produce      json
// @Param        request body authRequest true "Данные аутентификации"
// @Success      200 {object} map[string]string "Успешная авторизация, возвращает токен"
// @Failure      400 {object} errorResponse "Некорректный JSON или пустые поля"
// @Failure      401 {object} errorResponse "Неверный логин или пароль"
// @Failure      500 {object} errorResponse "Внутренняя ошибка сервера"
// @Router       /api/user/login [post]
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req authRequest
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "Некорректный JSON", err)
		return
	}

	if req.Login == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "Логин и пароль обязательны", nil)
		return
	}

	token, err := h.svc.LoginUser(req.Login, req.Password)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) || errors.Is(err, domain.ErrInvalidPassword) {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Неверный логин или пароль", err)
			return
		}
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Внутренняя ошибка сервера", err)
		return
	}
	writeJSON(w, 200, map[string]string{
		"token": fmt.Sprintf("%s", token),
	})
	w.WriteHeader(http.StatusOK)

}

// CreateOrder обрабатывает POST /api/user/orders.
// @Summary      Создание заказа
// @Description  Принимает номер заказа для расчета баллов лояльности. Требуется авторизация.
// @Tags         orders
// @Security     BearerAuth
// @Accept       text/plain
// @Produce      json
// @Param        orderNumber body string true "Номер заказа (должен проходить алгоритм Луна)"
// @Success      202 {object} domain.Order "Новый заказ принят в обработку"
// @Success      200 "Заказ уже загружен этим пользователем"
// @Failure      401 {object} errorResponse "Пользователь не авторизован"
// @Failure      409 {object} errorResponse "Заказ принадлежит другому пользователю"
// @Failure      422 {object} errorResponse "Неверный формат номера заказа"
// @Failure      500 {object} errorResponse "Внутренняя ошибка сервера"
// @Router       /api/user/orders [post]
func (h *Handler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Пользователь не авторизован", nil)
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "Не удалось прочитать тело запроса", err)
		return
	}
	orderNumber := string(body)
	order, err := h.svc.CreateOrder(userID, orderNumber)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidOrder) {
			writeError(w, http.StatusUnprocessableEntity, "INVALID_ORDER", "Неверный формат номера заказа", err)
			return
		}
		if errors.Is(err, domain.ErrOrderOwnedByUser) {
			w.WriteHeader(http.StatusOK)
			return
		}
		if errors.Is(err, domain.ErrOrderExists) {
			writeError(w, http.StatusConflict, "CONFLICT", "Заказ уже загружен другим пользователем", err)
			return
		}
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Ошибка создания заказа", err)
		return
	}
	writeJSON(w, http.StatusAccepted, order)

}

// GetOrders обрабатывает GET /api/user/orders.
// @Summary      Получение списка заказов
// @Description  Возвращает все заказы текущего авторизованного пользователя
// @Tags         orders
// @Security     BearerAuth
// @Produce      json
// @Success      200 {array} domain.Order "Список заказов"
// @Success      204 "Нет заказов"
// @Failure      401 {object} errorResponse "Пользователь не авторизован"
// @Router       /api/user/orders [get]
func (h *Handler) GetOrders(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Пользователь не авторизован", nil)
		return
	}

	orders, _ := h.svc.GetUserOrders(userID)

	if len(orders) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	writeJSON(w, http.StatusOK, orders)
}

// GetBalance обрабатывает GET /api/user/balance.
// @Summary      Получение баланса
// @Description  Возвращает текущий баланс пользователя и общую сумму списанных баллов
// @Tags         balance
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} domain.Balance "Текущий баланс"
// @Failure      401 {object} errorResponse "Пользователь не авторизован"
// @Router       /api/user/balance [get]
func (h *Handler) GetBalance(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Пользователь не авторизован", nil)
		return
	}

	balance, _ := h.svc.GetBalance(userID)
	writeJSON(w, http.StatusOK, balance)
}

type withdrawRequest struct {
	Order string  `json:"order"`
	Sum   float64 `json:"sum"`
}

// Withdraw обрабатывает POST /api/user/balance/withdraw.
// @Summary      Списание баллов
// @Description  Списывает баллы в счет указанного номера заказа. Требуется авторизация.
// @Tags         balance
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        request body withdrawRequest true "Параметры списания"
// @Success      200 "Успешное списание"
// @Failure      401 {object} errorResponse "Пользователь не авторизован"
// @Failure      402 {object} errorResponse "Недостаточно средств на балансе"
// @Failure      422 {object} errorResponse "Неверный номер заказа"
// @Failure      500 {object} errorResponse "Внутренняя ошибка сервера"
// @Router       /api/user/balance/withdraw [post]
func (h *Handler) Withdraw(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Пользователь не авторизован", nil)
		return
	}
	defer r.Body.Close()

	var req withdrawRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "Некорректный JSON", err)
		return
	}

	err := h.svc.Withdraw(userID, req.Order, req.Sum)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidOrder) {
			writeError(w, http.StatusUnprocessableEntity, "INVALID_ORDER", "Неверный номер заказа", err)
			return
		}
		if errors.Is(err, domain.ErrInsufficientFunds) {
			writeError(w, http.StatusPaymentRequired, "INSUFFICIENT_FUNDS", "Недостаточно средств на балансе", err)
			return
		}
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Ошибка при списании", err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// GetWithdrawals обрабатывает GET /api/user/withdrawals.
// @Summary      Получение списаний
// @Description  Возвращает историю списаний пользователя. Требуется авторизация.
// @Tags         balance
// @Security     BearerAuth
// @Produce      json
// @Success      200 {array} domain.Withdrawal "Список списаний"
// @Success      204 "Списаний нет"
// @Failure      401 {object} errorResponse "Пользователь не авторизован"
// @Failure      500 {object} errorResponse "Ошибка получения списаний"
// @Router       /api/user/withdrawals [get]
func (h *Handler) GetWithdrawals(w http.ResponseWriter, r *http.Request) {
	userID, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Пользователь не авторизован", nil)
		return
	}

	withdrawals, err := h.svc.GetWithdrawals(userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Ошибка получения списаний", err)
		return
	}

	if len(withdrawals) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	writeJSON(w, http.StatusOK, withdrawals)
}

// ExportStats обрабатывает POST /api/stats/export.
// @Summary      Экспорт статистики
// @Description  Собирает статистику системы и записывает её в файл stats.txt в корне проекта. Требуется авторизация.
// @Tags         stats
// @Security     BearerAuth
// @Produce      json
// @Success      200 "Успешно записано в файл"
// @Failure      401 {object} errorResponse "Доступ запрещен"
// @Failure      500 {object} errorResponse "Не удалось собрать статистику или записать файл"
// @Router       /api/stats/export [post]
func (h *Handler) ExportStats(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	_, ok := UserIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Доступ запрещен", nil)
		return
	}

	userCount, ordersMap, totalAccrual, totalWithdrawn, err := h.svc.GetSystemStats()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Не удалось собрать статистику", err)
		return
	}

	report := "Отчёт системы Gopherledger\n"
	report += fmt.Sprintf("Время генерации: %s\n", time.Now().Format("02.01.2006 15:04:05"))
	report += fmt.Sprintf("Зарегистрировано пользователей: %d\n", userCount)
	report += fmt.Sprintf("Всего заказов: %d\n", len(ordersMap))
	report += "Распределение по статусам:\n"
	for status, count := range ordersMap {
		report += fmt.Sprintf("  - %s: %d\n", status, count)
	}
	report += fmt.Sprintf("Суммарно начислено баллов: %.2f\n", totalAccrual)
	report += fmt.Sprintf("Суммарно списано баллов: %.2f\n", totalWithdrawn)

	err = os.WriteFile("stats.txt", []byte(report), 0644)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "FILE_ERROR", "Ошибка записи файла на диск", err)
		return
	}

	w.WriteHeader(http.StatusOK)
}


type contextKey string

const CtxKeyUserID contextKey = "userID"

// UserIDFromContext извлекает ID аутентифицированного пользователя из контекста.
// Возвращает 0, false если значение отсутствует.
func UserIDFromContext(ctx context.Context) (int64, bool) {
	val := ctx.Value(CtxKeyUserID)
	if val == nil {
		return 0, false
	}
	userID, ok := val.(int64)
	return userID, ok
}
