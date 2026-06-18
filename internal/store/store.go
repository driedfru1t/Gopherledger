package store

import (
	"gopherledger/internal/domain"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type Store struct {
	// users хранит пользователей по их ID
	muForUser sync.RWMutex // защищает users и usersByLogin
	users     map[int64]*domain.User
	// usersByLogin хранит пользователей по логину - для быстрого поиска при авторизации
	usersByLogin map[string]*domain.User

	// orders хранит заказы по номеру заказа
	muOrders sync.RWMutex
	orders   map[string]*domain.Order

	// balances хранит текущий баланс каждого пользователя по его ID
	muBalances sync.RWMutex
	balances   map[int64]*domain.Balance

	// withdrawals хранит историю списаний для каждого пользователя по его ID
	muWithdrawals sync.RWMutex
	withdrawals   map[int64][]*domain.Withdrawal

	// nextID используется для генерации уникальных числовых ID
	nextID int64
}

// New создаёт и возвращает новое пустое хранилище.
func New() *Store {
	return &Store{
		users:        make(map[int64]*domain.User),
		usersByLogin: make(map[string]*domain.User),
		orders:       make(map[string]*domain.Order),
		balances:     make(map[int64]*domain.Balance),
		withdrawals:  make(map[int64][]*domain.Withdrawal),
		nextID:       math.MinInt64,
	}
}

// CreateUser добавляет нового пользователя.
// Возвращает domain.ErrUserExists если логин уже занят.
func (s *Store) CreateUser(login, passwordHash string) (*domain.User, error) {
	var newID int64
	var user *domain.User
	err := func() error {
		s.muForUser.Lock()
		defer s.muForUser.Unlock()

		if _, exists := s.usersByLogin[login]; exists {
			return domain.ErrUserExists
		}

		newID = atomic.AddInt64(&s.nextID, 1)
		user = &domain.User{
			ID:           newID,
			Login:        login,
			PasswordHash: passwordHash,
		}

		s.usersByLogin[login] = user
		s.users[newID] = user
		return nil
	}()

	if err != nil {
		return nil, err
	}

	s.muBalances.Lock()
	defer s.muBalances.Unlock()

	s.balances[newID] = &domain.Balance{
		Current:   0,
		Withdrawn: 0,
	}

	return user, nil
}

// GetUserByLogin возвращает пользователя по логину.
// Возвращает domain.ErrUserNotFound если пользователь не найден.
func (s *Store) GetUserByLogin(login string) (*domain.User, error) {
	s.muForUser.RLock()
	defer s.muForUser.RUnlock()
	if val, exit := s.usersByLogin[login]; !exit {
		return nil, domain.ErrUserNotFound
	} else {
		return val, nil
	}
}

// CreateOrder добавляет новый заказ для пользователя.
// Возвращает domain.ErrOrderOwnedByUser если этот пользователь уже загружал этот номер.
// Возвращает domain.ErrOrderExists если номер принадлежит другому пользователю.
func (s *Store) CreateOrder(userID int64, number string) (*domain.Order, error) {
	s.muOrders.Lock()
	defer s.muOrders.Unlock()
	if val, exist := s.orders[number]; exist {
		if val.UserID == userID {
			return nil, domain.ErrOrderOwnedByUser
		}
		return nil, domain.ErrOrderExists
	}

	newID := atomic.AddInt64(&s.nextID, 1)

	newOrder := &domain.Order{
		ID:         newID,
		UserID:     userID,
		Number:     number,
		Status:     domain.OrderStatusNew,
		UploadedAt: time.Now(),
	}

	s.orders[number] = newOrder
	return newOrder, nil
}

// GetUserOrders возвращает все заказы пользователя, сначала новые.
func (s *Store) GetUserOrders(userID int64) ([]domain.Order, error) {
	s.muOrders.RLock()
	defer s.muOrders.RUnlock()
	var result []domain.Order
	for _, v := range s.orders {
		if v.UserID == userID {
			result = append(result, *v)
		}
	}
	slices.SortFunc(result, func(a, b domain.Order) int {
		if a.UploadedAt.After(b.UploadedAt) {
			return -1
		}
		if a.UploadedAt.Before(b.UploadedAt) {
			return 1
		}
		return 0
	})
	return result, nil

}

// GetOrdersForProcessing возвращает все заказы в статусе NEW или PROCESSING.
func (s *Store) GetOrdersForProcessing() ([]domain.Order, error) {
	s.muOrders.RLock()
	defer s.muOrders.RUnlock()

	var result []domain.Order
	for _, value := range s.orders {
		if status := value.Status; status == domain.OrderStatusNew || status == domain.OrderStatusProcessing {
			result = append(result, *value)
		}
	}
	return result, nil
}

// UpdateOrderStatus обновляет статус и начисление заказа.
// Если статус PROCESSED и accrual > 0, баланс пользователя пополняется.
func (s *Store) UpdateOrderStatus(number, status string, accrual float64) error {
	var userID int64

	err := func() error {
		s.muOrders.Lock()
		defer s.muOrders.Unlock()

		order, ok := s.orders[number]
		if !ok {
			return domain.ErrInvalidOrder
		}

		order.Accrual = accrual
		order.Status = status
		userID = order.UserID

		return nil
	}()

	if err != nil {
		return err
	}

	if status == domain.OrderStatusProcessed && accrual > 0 {
		s.muBalances.Lock()
		defer s.muBalances.Unlock()

		if bal, ok := s.balances[userID]; ok {
			bal.Current += accrual
		}
	}
	return nil
}

// GetBalance возвращает баланс пользователя.
func (s *Store) GetBalance(userID int64) (domain.Balance, error) {
	s.muBalances.RLock()
	defer s.muBalances.RUnlock()

	balance, ok := s.balances[userID]

	if !ok {
		return domain.Balance{}, domain.ErrUserNotFound
	}

	return *balance, nil

}

// Withdraw списывает сумму с баланса и записывает операцию.
// Возвращает domain.ErrInsufficientFunds если баланса не хватает.
func (s *Store) Withdraw(userID int64, orderNumber string, sum float64) error {
	err := func() error {
		s.muBalances.Lock()
		defer s.muBalances.Unlock()

		bal, ok := s.balances[userID]
		if !ok {
			return domain.ErrUserNotFound
		}

		if sum > bal.Current {
			return domain.ErrInsufficientFunds
		}
		bal.Current -= sum
		bal.Withdrawn += sum
		return nil
	}()

	if err != nil {
		return err
	}

	s.muWithdrawals.Lock()
	defer s.muWithdrawals.Unlock()

	withdrawal := &domain.Withdrawal{
		ID:          atomic.AddInt64(&s.nextID, 1),
		UserID:      userID,
		OrderNumber: orderNumber,
		Sum:         sum,
		ProcessedAt: time.Now(),
	}

	s.withdrawals[userID] = append(s.withdrawals[userID], withdrawal)

	return nil
}

// GetWithdrawals возвращает историю списаний пользователя, сначала новые.
func (s *Store) GetWithdrawals(userID int64) ([]domain.Withdrawal, error) {
	s.muWithdrawals.RLock()
	defer s.muWithdrawals.RUnlock()

	withdrawals, ok := s.withdrawals[userID]

	if !ok || len(withdrawals) == 0 {
		return nil, nil
	}

	result := make([]domain.Withdrawal, len(withdrawals))
	for i, w := range withdrawals {
		result[i] = *w
	}

	slices.SortFunc(result, func(a, b domain.Withdrawal) int {
		return b.ProcessedAt.Compare(a.ProcessedAt)
	})

	return result, nil

}

func (s *Store) GetOverallStats() (int, map[string]int, float64, float64, error) {
	s.muForUser.RLock()
	userCount := len(s.users)
	s.muForUser.RUnlock()

	s.muOrders.RLock()
	statusCounts := make(map[string]int)
	var totalAccrual float64
	for _, order := range s.orders {
		statusCounts[order.Status]++
		totalAccrual += order.Accrual
	}
	s.muOrders.RUnlock()

	s.muWithdrawals.RLock()
	var totalWithdrawn float64
	for _, userWithdrawals := range s.withdrawals {
		for _, w := range userWithdrawals {
			totalWithdrawn += w.Sum
		}
	}
	s.muWithdrawals.RUnlock()

	return userCount, statusCounts, totalAccrual, totalWithdrawn, nil
}
