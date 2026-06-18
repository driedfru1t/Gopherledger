package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"gopherledger/internal/auth"
	"gopherledger/internal/domain"
	"log"
	"math/rand"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

type OrderStore interface {
	CreateUser(login, passwordHash string) (*domain.User, error)
	GetUserByLogin(login string) (*domain.User, error)
	CreateOrder(userID int64, number string) (*domain.Order, error)
	GetUserOrders(userID int64) ([]domain.Order, error)
	GetOrdersForProcessing() ([]domain.Order, error)
	UpdateOrderStatus(number, status string, accrual float64) error
	GetBalance(userID int64) (domain.Balance, error)
	Withdraw(userID int64, orderNumber string, sum float64) error
	GetWithdrawals(userID int64) ([]domain.Withdrawal, error)
	GetOverallStats() (int, map[string]int, float64, float64, error)
}

type Service struct {
	repo OrderStore

	mu               sync.Mutex
	processingOrders map[string]bool
}

// New создаёт Service.
func New(repo OrderStore) *Service {
	return &Service{
		repo:             repo,
		processingOrders: make(map[string]bool),
	}
}


// RegisterUser регистрирует нового пользователя и возвращает токен аутентификации.
func (s *Service) RegisterUser(login, password string) (string, error) {
	hash := sha256.Sum256([]byte(password))

	passwordHash := fmt.Sprintf("%x", hash)
	user, err := s.repo.CreateUser(login, passwordHash)
	if err != nil {
		return "", err
	}
	return auth.GenerateToken(user.ID)
}

// LoginUser проверяет учётные данные и возвращает токен аутентификации.
func (s *Service) LoginUser(login, password string) (string, error) {
	user, err := s.repo.GetUserByLogin(login)
	if err != nil {
		return "", err
	}

	hash := sha256.Sum256([]byte(password))
	passwordHash := fmt.Sprintf("%x", hash)
	if user.PasswordHash != passwordHash {
		return "", domain.ErrInvalidPassword
	}

	return auth.GenerateToken(user.ID)
}

// CreateOrder проверяет номер заказа по алгоритму Луна и сохраняет заказ.
func (s *Service) CreateOrder(userID int64, number string) (*domain.Order, error) {
	if !validateLuhn(number) {
		return nil, domain.ErrInvalidOrder
	}
	return s.repo.CreateOrder(userID, number)
}

// GetUserOrders возвращает все заказы пользователя.
func (s *Service) GetUserOrders(userID int64) ([]domain.Order, error) {
	return s.repo.GetUserOrders(userID)
}

// GetBalance возвращает текущий баланс пользователя.
func (s *Service) GetBalance(userID int64) (domain.Balance, error) {
	return s.repo.GetBalance(userID)
}

// Withdraw проверяет номер заказа по алгоритму Луна и списывает сумму с баланса.
func (s *Service) Withdraw(userID int64, orderNumber string, sum float64) error {
	if !validateLuhn(orderNumber) {
		return domain.ErrInvalidOrder
	}
	return s.repo.Withdraw(userID, orderNumber, sum)
}

// GetWithdrawals возвращает историю списаний пользователя.
func (s *Service) GetWithdrawals(userID int64) ([]domain.Withdrawal, error) {
	return s.repo.GetWithdrawals(userID)
}

// validateLuhn проверяет контрольную сумму номера заказа по алгоритму Луна.
// Вызывается при загрузке заказа и при списании баллов.
func validateLuhn(number string) bool {
	var sum int
	nDigits := len(number)
	if nDigits == 0 {
		return false
	}

	parity := nDigits % 2
	for i, r := range number {
		digit, err := strconv.Atoi(string(r))
		if err != nil {
			return false
		}
		if i%2 == parity {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
	}
	return sum%10 == 0
}

// StartAccrualWorker запускает фоновый цикл, который каждые 3 секунды
// передаёт необработанные заказы в processAllPendingOrders.
// Останавливается при отмене ctx.
func (s *Service) StartAccrualWorker(ctx context.Context, workerers, interval int) {
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.processAllPendingOrders(ctx, workerers)
		}
	}
}


func (s *Service) processAllPendingOrders(ctx context.Context, countWorker int) {
	orders, err := s.repo.GetOrdersForProcessing()
	if err != nil {
		log.Printf("воркер: ошибка получения заказов: %v", err)
		return
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(countWorker)

	for _, order := range orders {
		orderNumber := order.Number
		s.mu.Lock()
		if s.processingOrders[orderNumber] {
			s.mu.Unlock()
			continue
		}

		s.processingOrders[orderNumber] = true
		s.mu.Unlock()

		g.Go(func() error {
			defer func() {
				s.mu.Lock()
				delete(s.processingOrders, orderNumber)
				s.mu.Unlock()
			}()

			s.processOrder(gctx, orderNumber)
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		log.Printf("воркер: ошибка группы: %v", err)
	}
}

// processOrder обрабатывает один заказ
func (s *Service) processOrder(ctx context.Context, number string) {
	err := s.repo.UpdateOrderStatus(number, domain.OrderStatusProcessing, 0)
	if err != nil {
		log.Printf("воркер: не удалось перевести заказ %s в статус PROCESSING: %v", number, err)
	}

	select {
	case <-time.After(randomDelay()):

	case <-ctx.Done():
		return
	}

	var status string
	var accrual float64

	if isInvalid() {
		status = domain.OrderStatusInvalid
		accrual = 0
	} else {
		status = domain.OrderStatusProcessed
		accrual = randomAccrual()
	}

	err = s.repo.UpdateOrderStatus(number, status, accrual)
	if err != nil {
		log.Printf("воркер: ошибка сохранения результата для заказа %s: %v", number, err)
	}
}

func (s *Service) GetSystemStats() (int, map[string]int, float64, float64, error) {
	return s.repo.GetOverallStats()
}


func randomAccrual() float64 {
	return float64(rand.Intn(491) + 10)
}

func randomDelay() time.Duration {
	return time.Duration(rand.Intn(5)+2) * time.Second
}

func isInvalid() bool {
	return rand.Intn(10) == 0
}
