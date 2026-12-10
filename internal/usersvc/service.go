// Package usersvc — сервис «Пользователи»: владеет users_db
// (users, user_referrals, cards, user_services). Бизнес-возможность:
// профили, баланс, рефералы, избранное.
package usersvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/events"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/samantonio28/subscriber-inf/internal/redis"
	"github.com/samantonio28/subscriber-inf/internal/service"
)

type Service struct {
	pool      *pgxpool.Pool
	users     domain.UserRepository
	favorites domain.UserServiceRepository
	redis     *redis.Client
	publisher *events.Publisher
	log       logger.Logger
}

func New(pool *pgxpool.Pool, redisClient *redis.Client, publisher *events.Publisher, log logger.Logger) (*Service, error) {
	users, err := service.NewUserRepo(pool)
	if err != nil {
		return nil, err
	}
	favorites, err := service.NewUserServiceRepo(pool)
	if err != nil {
		return nil, err
	}
	return &Service{pool: pool, users: users, favorites: favorites, redis: redisClient, publisher: publisher, log: log}, nil
}

// ---------- DTO (внутренний контракт, documentation/contracts/internal-api.md) ----------

type createUserRequest struct {
	Email        string  `json:"email"`
	Password     string  `json:"password"`
	UserName     string  `json:"user_name"`
	Age          int     `json:"age"`
	Balance      int     `json:"balance"`
	ReferralCode *string `json:"referral_code"` // код пригласившего (опционально)
}

type userResponse struct {
	UserID       string  `json:"user_id"`
	Email        string  `json:"email"`
	UserName     string  `json:"user_name"`
	Age          int     `json:"age"`
	Balance      int     `json:"balance"`
	ReferralCode *string `json:"referral_code,omitempty"`
	Role         string  `json:"role"`
}

func toUserResponse(u domain.User) userResponse {
	role := string(u.Role)
	if role == "" {
		role = "user"
	}
	return userResponse{
		UserID:       u.UserID.String(),
		Email:        u.Email,
		UserName:     u.UserName,
		Age:          u.Age,
		Balance:      u.Balance,
		ReferralCode: u.ReferralCode,
		Role:         role,
	}
}

type balanceRequest struct {
	Delta         int    `json:"delta"`           // +пополнение, −списание
	Reason        string `json:"reason"`          // для лога/трейса
	IdempotencyKey string `json:"idempotency_key"` // защита от повторного списания
}

type balanceResponse struct {
	UserID  string `json:"user_id"`
	Balance int    `json:"balance"`
}

type snapshotResponse struct {
	UsersCount     int `json:"users_count"`
	ReferralsCount int `json:"referrals_count"`
}

// ---------- Routes ----------

func (s *Service) Register(r *mux.Router) {
	r.HandleFunc("/internal/users", s.create).Methods(http.MethodPost)
	r.HandleFunc("/internal/users/{id}", s.get).Methods(http.MethodGet)
	r.HandleFunc("/internal/users/{id}/balance", s.balance).Methods(http.MethodPost)
	r.HandleFunc("/internal/users/{id}/favorites", s.addFavorite).Methods(http.MethodPost)
	r.HandleFunc("/internal/users/{id}/favorites/{service_id}", s.removeFavorite).Methods(http.MethodDelete)
	r.HandleFunc("/internal/users/{id}/favorites", s.listFavorites).Methods(http.MethodGet)
	r.HandleFunc("/internal/favorites/service/{service_id}", s.favoritesByService).Methods(http.MethodGet)
	r.HandleFunc("/internal/stats/snapshot", s.snapshot).Methods(http.MethodGet)
}

// ---------- Handlers ----------

// create — POST /internal/users. Реферальная связь фиксируется здесь,
// а событие user.referred уходит в catalog-svc (создаёт 2 промокода —
// замена DB-триггера из монолита).
func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.Email == "" || req.Password == "" || req.UserName == "" {
		respondErr(w, http.StatusBadRequest, "email, password and user_name are required")
		return
	}

	user := domain.User{
		UserID:   uuid.New(),
		Email:    req.Email,
		Password: req.Password,
		UserName: req.UserName,
		Age:      req.Age,
		Balance:  req.Balance,
		Role:     domain.RoleUser,
	}
	if user.Balance < 0 {
		respondErr(w, http.StatusBadRequest, "balance must be non-negative")
		return
	}

	if err := s.users.StoreUser(r.Context(), user); err != nil {
		if errors.Is(err, domain.ErrUserAlreadyExists) || isUniqueViolation(err) {
			respondErr(w, http.StatusConflict, "user with this email already exists")
			return
		}
		respondErr(w, http.StatusInternalServerError, "failed to store user: "+err.Error())
		return
	}

	// Реферал: найти пригласившего и зафиксировать связь + событие.
	if req.ReferralCode != nil && *req.ReferralCode != "" {
		inviter, err := s.users.GetUserByReferralCode(r.Context(), *req.ReferralCode)
		if err == nil {
			if err := s.users.StoreReferral(r.Context(), inviter.UserID, user.UserID); err != nil {
				s.log.Error("failed to store referral", err)
			} else if err := s.publisher.Publish(r.Context(), events.UserReferred, events.ReferredPayload{
				ReferrerID: inviter.UserID.String(),
				ReferredID: user.UserID.String(),
			}); err != nil {
				s.log.Error("failed to publish user.referred", err)
			}
		} else {
			s.log.Error("referral code not found", err)
		}
	}

	respondJSON(w, http.StatusCreated, toUserResponse(user))
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	user, err := s.users.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			respondErr(w, http.StatusNotFound, "user not found")
			return
		}
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, toUserResponse(user))
}

// balance — атомарное изменение баланса с идемпотентностью по ключу.
// Списание (delta<0) отклоняется, если средств недостаточно (409).
func (s *Service) balance(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	var req balanceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}

	// Идемпотентность: ключ уже обработан — просто возвращаем текущий баланс.
	if req.IdempotencyKey != "" {
		first, err := s.redis.SetNX(r.Context(), "bal:"+req.IdempotencyKey, "1", 24*time.Hour)
		if err == nil && !first {
			user, err := s.users.GetUser(r.Context(), id)
			if err != nil {
				respondErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			respondJSON(w, http.StatusOK, balanceResponse{UserID: id.String(), Balance: user.Balance})
			return
		}
	}

	newBalance, err := s.applyBalance(r.Context(), id, req.Delta)
	if err != nil {
		if errors.Is(err, errInsufficientFunds) {
			respondErr(w, http.StatusConflict, "insufficient funds")
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			respondErr(w, http.StatusNotFound, "user not found")
			return
		}
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, balanceResponse{UserID: id.String(), Balance: newBalance})
}

var errInsufficientFunds = errors.New("insufficient funds")

// applyBalance — атомарный UPDATE: баланс меняется и не уходит ниже нуля.
func (s *Service) applyBalance(ctx context.Context, id uuid.UUID, delta int) (int, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE users SET balance = balance + $1 WHERE user_id = $2 AND balance + $1 >= 0`,
		delta, id)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		// Либо пользователя нет, либо недостаточно средств — различим запросом.
		var exists bool
		err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE user_id = $1)`, id).Scan(&exists)
		if err != nil {
			return 0, err
		}
		if !exists {
			return 0, pgx.ErrNoRows
		}
		return 0, errInsufficientFunds
	}
	var balance int
	if err := s.pool.QueryRow(ctx, `SELECT balance FROM users WHERE user_id = $1`, id).Scan(&balance); err != nil {
		return 0, err
	}
	return balance, nil
}

func (s *Service) addFavorite(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	var req struct {
		ServiceID int `json:"service_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ServiceID <= 0 {
		respondErr(w, http.StatusBadRequest, "service_id is required")
		return
	}
	if err := s.favorites.Add(r.Context(), id, req.ServiceID); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, map[string]any{"user_id": id.String(), "service_id": req.ServiceID})
}

func (s *Service) removeFavorite(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	var sid int
	if _, err := fmt.Sscanf(mux.Vars(r)["service_id"], "%d", &sid); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid service_id")
		return
	}
	if err := s.favorites.Remove(r.Context(), id, sid); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) listFavorites(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil {
		respondErr(w, http.StatusBadRequest, "invalid user_id")
		return
	}
	ids, err := s.favorites.ListByUser(r.Context(), id)
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, ids)
}

func (s *Service) favoritesByService(w http.ResponseWriter, r *http.Request) {
	var sid int
	if _, err := fmt.Sscanf(mux.Vars(r)["service_id"], "%d", &sid); err != nil {
		respondErr(w, http.StatusBadRequest, "invalid service_id")
		return
	}
	ids, err := s.favorites.ListByService(r.Context(), sid)
	if err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, ids)
}

// snapshot — данные для bootstrap read model stats-svc.
func (s *Service) snapshot(w http.ResponseWriter, r *http.Request) {
	var out snapshotResponse
	if err := s.pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM users`).Scan(&out.UsersCount); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM user_referrals`).Scan(&out.ReferralsCount); err != nil {
		respondErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, out)
}

// ---------- helpers ----------

func isUniqueViolation(err error) bool {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		return pgErr.SQLState() == "23505"
	}
	return false
}

func respondJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func respondErr(w http.ResponseWriter, status int, msg string) {
	respondJSON(w, status, map[string]string{"message": msg})
}
