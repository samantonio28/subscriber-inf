package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/oapi-codegen/runtime/types"
	"github.com/samantonio28/subscriber-inf/internal/api"
	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/logger"
	"github.com/samantonio28/subscriber-inf/internal/redis"
	"github.com/samantonio28/subscriber-inf/internal/service"
	"github.com/samantonio28/subscriber-inf/internal/usecase"
	"github.com/samantonio28/subscriber-inf/pkg/utils"
)

// checkUserAccess проверяет, имеет ли аутентифицированный пользователь доступ к данным targetUserID.
// Возвращает true, если доступ разрешён.
func checkUserAccess(ctx context.Context, targetUserID uuid.UUID) bool {
	authUserID, ok := UserIDFromContext(ctx)
	if !ok {
		// нет аутентификации — разрешаем (для обратной совместимости)
		return true
	}
	authRole, _ := UserRoleFromContext(ctx)
	if authRole == domain.RoleAdmin {
		return true
	}
	if authRole == domain.RoleAnalyst {
		// аналитик не может выполнять операции с пользовательскими данными
		return false
	}
	// role user
	return authUserID == targetUserID.String()
}

// checkAnalystAccess проверяет, является ли аутентифицированный пользователь аналитиком.
// Если да, то возвращает true только для запросов статистики (должно обрабатываться отдельно).
func checkAnalystAccess(ctx context.Context) bool {
	authRole, ok := UserRoleFromContext(ctx)
	if !ok {
		return false
	}
	return authRole == domain.RoleAnalyst
}

// checkAdminAccess проверяет, является ли аутентифицированный пользователь администратором.
func checkAdminAccess(ctx context.Context) bool {
	authRole, ok := UserRoleFromContext(ctx)
	if !ok {
		return false
	}
	return authRole == domain.RoleAdmin
}

type SubsServer struct {
	CreateSubUC  usecase.CreateSubUC
	DeleteSubUC  usecase.DeleteSubUC
	GetSubUC     usecase.GetSubUC
	GetSubsUC    usecase.GetSubsUC
	TotalCostsUC usecase.TotalCostsUC
	UpdateSubUC  usecase.UpdateSubUC
	// Promocode usecases
	CreatePromocodeUC usecase.CreatePromocodeUC
	DeletePromocodeUC usecase.DeletePromocodeUC
	GetPromocodeUC    usecase.GetPromocodeUC
	UpdatePromocodeUC usecase.UpdatePromocodeUC
	ApplyPromocodeUC  usecase.ApplyPromocodeUC
	// Subscription plan usecases
	CreateSubscriptionPlanUC usecase.CreateSubscriptionPlanUC
	GetSubscriptionPlanUC    usecase.GetSubscriptionPlanUC
	UpdateSubscriptionPlanUC usecase.UpdateSubscriptionPlanUC
	DeleteSubscriptionPlanUC usecase.DeleteSubscriptionPlanUC
	// Stats overview usecase
	StatsOverviewUC usecase.StatsOverviewUC
	// Filtering usecases
	GetFilteredPromocodesUC        usecase.GetFilteredPromocodesUC
	GetFilteredSubscriptionPlansUC usecase.GetFilteredSubscriptionPlansUC

	CreateUserUC           usecase.CreateUserUC
	PurchaseSubscriptionUC usecase.PurchaseSubscriptionUC
	GetUserUC              usecase.GetUserUC
	// Favorites usecases
	AddServiceToFavoritesUC      usecase.AddServiceToFavoritesUC
	DeleteServiceFromFavoritesUC usecase.DeleteServiceFromFavoritesUC
	ListUserFavoritesUC          usecase.ListUserFavoritesUC
	ListFavoritesByServiceUC     usecase.ListFavoritesByServiceUC
	// Auth usecases (ЛР №5): 2FA по email, лимит попыток, блокировка/восстановление
	RegisterAuthUC   usecase.RegisterAuthUC
	LoginUC          usecase.LoginUC
	VerifyAuthCodeUC usecase.VerifyAuthCodeUC
	ChangePasswordUC usecase.ChangePasswordUC
	RecoverAuthUC    usecase.RecoverAuthUC
	logger           *logger.LogrusLogger
}

func NewSubsServer(
	repo domain.SubscriptionRepository,
	promoRepo domain.PromocodeRepository,
	planRepo domain.SubscriptionPlanRepository,
	planCache domain.SubscriptionPlanCache,
	promoCache domain.PromocodeCache,
	statsService domain.StatsService,
	userRepo domain.UserRepository,
	paymentRepo domain.PaymentRepository,
	userServiceRepo domain.UserServiceRepository,
	redisClient *redis.Client,
	logger *logger.LogrusLogger,
) (*SubsServer, error) {
	// Все юзкейсы создаются по одному шаблону: конструктор + проверка ошибки.
	// Список пар «имя → конструктор» прогоняется через цикл, что держит
	// цикломатическую сложность функции константой независимо от числа юзкейсов (ЛР №7).
	type namedCtor struct {
		name string
		make func() (any, error)
	}
	ctors := []namedCtor{
		{"CreateSubUC", func() (any, error) { return usecase.NewCreateSubUC(repo, logger) }},
		{"DeleteSubUC", func() (any, error) { return usecase.NewDeleteSubUC(repo, logger) }},
		{"GetSubUC", func() (any, error) { return usecase.NewGetSubUC(repo, logger) }},
		{"GetSubsUC", func() (any, error) { return usecase.NewGetSubsUC(repo, logger) }},
		{"TotalCostsUC", func() (any, error) { return usecase.NewTotalCostsUC(repo, logger) }},
		{"UpdateSubUC", func() (any, error) { return usecase.NewUpdateSubUC(repo, logger) }},
		{"CreatePromocodeUC", func() (any, error) { return usecase.NewCreatePromocodeUC(promoRepo, logger) }},
		{"DeletePromocodeUC", func() (any, error) { return usecase.NewDeletePromocodeUC(promoRepo, logger) }},
		{"GetPromocodeUC", func() (any, error) { return usecase.NewGetPromocodeUC(promoRepo, promoCache, logger) }},
		{"UpdatePromocodeUC", func() (any, error) { return usecase.NewUpdatePromocodeUC(promoRepo, promoCache, logger) }},
		{"ApplyPromocodeUC", func() (any, error) { return usecase.NewApplyPromocodeUC(repo, promoRepo, logger) }},
		{"StatsOverviewUC", func() (any, error) { return usecase.NewStatsOverviewUC(repo, promoRepo, statsService, logger) }},
		{"GetFilteredPromocodesUC", func() (any, error) { return usecase.NewGetFilteredPromocodesUC(promoRepo, logger) }},
		{"GetFilteredSubscriptionPlansUC", func() (any, error) { return usecase.NewGetFilteredSubscriptionPlansUC(planRepo, logger) }},
		{"CreateSubscriptionPlanUC", func() (any, error) { return usecase.NewCreateSubscriptionPlanUC(planRepo, logger) }},
		{"GetSubscriptionPlanUC", func() (any, error) { return usecase.NewGetSubscriptionPlanUC(planRepo, planCache, logger) }},
		{"UpdateSubscriptionPlanUC", func() (any, error) { return usecase.NewUpdateSubscriptionPlanUC(planRepo, planCache, logger) }},
		{"DeleteSubscriptionPlanUC", func() (any, error) { return usecase.NewDeleteSubscriptionPlanUC(planRepo, planCache, logger) }},
		{"CreateUserUC", func() (any, error) { return usecase.NewCreateUserUC(userRepo, logger) }},
		{"PurchaseSubscriptionUC", func() (any, error) { return usecase.NewPurchaseSubscriptionUC(userRepo, repo, paymentRepo, logger) }},
		{"GetUserUC", func() (any, error) { return usecase.NewGetUserUC(userRepo, logger) }},
		{"AddServiceToFavoritesUC", func() (any, error) { return usecase.NewAddServiceToFavoritesUC(userServiceRepo, logger) }},
		{"DeleteServiceFromFavoritesUC", func() (any, error) { return usecase.NewDeleteServiceFromFavoritesUC(userServiceRepo, logger) }},
		{"ListUserFavoritesUC", func() (any, error) { return usecase.NewListUserFavoritesUC(userServiceRepo, logger) }},
		{"ListFavoritesByServiceUC", func() (any, error) { return usecase.NewListFavoritesByServiceUC(userServiceRepo, logger) }},
	}

	mailer, err := service.NewOutboxMailer(redisClient)
	if err != nil {
		return nil, fmt.Errorf("failed to create OutboxMailer: %w", err)
	}
	ctors = append(ctors, []namedCtor{
		{"RegisterAuthUC", func() (any, error) { return usecase.NewRegisterAuthUC(userRepo, logger) }},
		{"LoginUC", func() (any, error) { return usecase.NewLoginUC(userRepo, redisClient, mailer, logger) }},
		{"VerifyAuthCodeUC", func() (any, error) { return usecase.NewVerifyAuthCodeUC(redisClient, logger) }},
		{"ChangePasswordUC", func() (any, error) { return usecase.NewChangePasswordUC(userRepo, redisClient, logger) }},
		{"RecoverAuthUC", func() (any, error) { return usecase.NewRecoverAuthUC(userRepo, redisClient, mailer, logger) }},
	}...)

	built := make(map[string]any, len(ctors))
	for _, c := range ctors {
		v, err := c.make()
		if err != nil {
			return nil, fmt.Errorf("failed to create %s: %w", c.name, err)
		}
		built[c.name] = v
	}

	return &SubsServer{
		CreateSubUC:  *built["CreateSubUC"].(*usecase.CreateSubUC),
		DeleteSubUC:  *built["DeleteSubUC"].(*usecase.DeleteSubUC),
		GetSubUC:     *built["GetSubUC"].(*usecase.GetSubUC),
		GetSubsUC:    *built["GetSubsUC"].(*usecase.GetSubsUC),
		TotalCostsUC: *built["TotalCostsUC"].(*usecase.TotalCostsUC),
		UpdateSubUC:  *built["UpdateSubUC"].(*usecase.UpdateSubUC),
		// Promocode
		CreatePromocodeUC: *built["CreatePromocodeUC"].(*usecase.CreatePromocodeUC),
		DeletePromocodeUC: *built["DeletePromocodeUC"].(*usecase.DeletePromocodeUC),
		GetPromocodeUC:    *built["GetPromocodeUC"].(*usecase.GetPromocodeUC),
		UpdatePromocodeUC: *built["UpdatePromocodeUC"].(*usecase.UpdatePromocodeUC),
		ApplyPromocodeUC:  *built["ApplyPromocodeUC"].(*usecase.ApplyPromocodeUC),
		// Subscription plan
		CreateSubscriptionPlanUC: *built["CreateSubscriptionPlanUC"].(*usecase.CreateSubscriptionPlanUC),
		GetSubscriptionPlanUC:    *built["GetSubscriptionPlanUC"].(*usecase.GetSubscriptionPlanUC),
		UpdateSubscriptionPlanUC: *built["UpdateSubscriptionPlanUC"].(*usecase.UpdateSubscriptionPlanUC),
		DeleteSubscriptionPlanUC: *built["DeleteSubscriptionPlanUC"].(*usecase.DeleteSubscriptionPlanUC),
		// Stats overview
		StatsOverviewUC: *built["StatsOverviewUC"].(*usecase.StatsOverviewUC),
		// Filtering
		GetFilteredPromocodesUC:        *built["GetFilteredPromocodesUC"].(*usecase.GetFilteredPromocodesUC),
		GetFilteredSubscriptionPlansUC: *built["GetFilteredSubscriptionPlansUC"].(*usecase.GetFilteredSubscriptionPlansUC),

		CreateUserUC:           *built["CreateUserUC"].(*usecase.CreateUserUC),
		PurchaseSubscriptionUC: *built["PurchaseSubscriptionUC"].(*usecase.PurchaseSubscriptionUC),
		GetUserUC:              *built["GetUserUC"].(*usecase.GetUserUC),
		// Favorites
		AddServiceToFavoritesUC:      *built["AddServiceToFavoritesUC"].(*usecase.AddServiceToFavoritesUC),
		DeleteServiceFromFavoritesUC: *built["DeleteServiceFromFavoritesUC"].(*usecase.DeleteServiceFromFavoritesUC),
		ListUserFavoritesUC:          *built["ListUserFavoritesUC"].(*usecase.ListUserFavoritesUC),
		ListFavoritesByServiceUC:     *built["ListFavoritesByServiceUC"].(*usecase.ListFavoritesByServiceUC),
		// Auth
		RegisterAuthUC:   *built["RegisterAuthUC"].(*usecase.RegisterAuthUC),
		LoginUC:          *built["LoginUC"].(*usecase.LoginUC),
		VerifyAuthCodeUC: *built["VerifyAuthCodeUC"].(*usecase.VerifyAuthCodeUC),
		ChangePasswordUC: *built["ChangePasswordUC"].(*usecase.ChangePasswordUC),
		RecoverAuthUC:    *built["RecoverAuthUC"].(*usecase.RecoverAuthUC),
		logger:           logger,
	}, nil
}

func (s *SubsServer) GetSubscriptions(w http.ResponseWriter, r *http.Request, params api.GetSubscriptionsParams) {
	userID := params.Uuid

	if !checkUserAccess(r.Context(), userID) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	dtos, err := s.GetSubsUC.SubsByUserID(r.Context(), userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "subscriptions not found",
			})
			return
		}
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to get subscriptions: " + err.Error(),
		})
		return
	}

	type subscriptionResponse struct {
		SubID       int64   `json:"sub_id"`
		ServiceName string  `json:"service_name"`
		Price       int64   `json:"price"`
		UserID      string  `json:"user_id"`
		SubType     string  `json:"sub_type"`
		StartDate   string  `json:"start_date"`
		EndDate     *string `json:"end_date,omitempty"`
	}

	subs := make([]subscriptionResponse, 0, len(dtos))
	for _, dto := range dtos {
		resp := subscriptionResponse{
			SubID:       int64(dto.SubID),
			ServiceName: dto.ServiceName,
			Price:       int64(dto.Price),
			UserID:      dto.UserID.String(),
			SubType:     dto.SubType,
			StartDate:   dto.StartDate.Format("01-2006"),
		}
		if !dto.EndDate.IsZero() {
			endDate := dto.EndDate.Format("01-2006")
			resp.EndDate = &endDate
		}
		subs = append(subs, resp)
	}

	utils.MakeResponse(w, http.StatusOK, subs)
}

func (s *SubsServer) PostSubscriptions(w http.ResponseWriter, r *http.Request) {
	var req api.Subscription
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid json",
		})
		return
	}

	var uID uuid.UUID
	if req.UserId != uuid.Nil {
		uID = req.UserId
	} else {
		uID = uuid.Nil
	}

	// Проверка прав доступа
	if uID != uuid.Nil {
		// Пользователь может создавать подписки только для себя
		if !checkUserAccess(r.Context(), uID) {
			utils.MakeResponse(w, http.StatusForbidden, map[string]string{
				"message": "access denied",
			})
			return
		}
	} else {
		// Создание подписки без пользователя разрешено только администратору
		if !checkAdminAccess(r.Context()) {
			utils.MakeResponse(w, http.StatusForbidden, map[string]string{
				"message": "access denied",
			})
			return
		}
	}

	stDate, err := time.Parse("01-2006", req.StartDate)
	if err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid start date: " + err.Error(),
		})
		return
	}

	var enDate time.Time
	if req.EndDate != nil {
		enDate, err = time.Parse("01-2006", *req.EndDate)
		if err != nil {
			utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
				"message": "invalid end date: " + err.Error(),
			})
			return
		}
	} else {
		enDate = time.Time{}
	}

	dto := usecase.SubscriptionDTO{
		SubID:       0,
		UserID:      uID,
		ServiceName: req.ServiceName,
		Price:       int(req.Price),
		SubType:     string(*req.SubType),
		StartDate:   stDate,
		EndDate:     enDate,
	}

	subID, err := s.CreateSubUC.NewSub(r.Context(), dto)
	if err != nil {
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to create subscription: " + err.Error(),
		})
		return
	}
	utils.MakeResponse(w, http.StatusCreated, map[string]string{
		"message": fmt.Sprintf("new sub_id: %d", subID),
	})
}

func (s *SubsServer) DeleteSubscriptionsId(w http.ResponseWriter, r *http.Request, id int) {
	// Только администратор может удалять подписки
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	err := s.DeleteSubUC.DeleteSub(r.Context(), id)
	if err != nil {
		if errors.Is(err, domain.ErrNoSubscriptionDeleted) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "subscription not found",
			})
			return
		}
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to delete subscription: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusNoContent, nil)
}

func (s *SubsServer) PostFavorites(w http.ResponseWriter, r *http.Request) {
	var req api.FavoriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"error": "invalid JSON",
		})
		return
	}

	// Проверка прав доступа: пользователь может добавлять в избранное только для себя
	if !checkUserAccess(r.Context(), req.UserId) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	err := s.AddServiceToFavoritesUC.Add(r.Context(), req.UserId, int(req.ServiceId))
	if err != nil {
		s.logger.Error("failed to add service to favorites", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to add service to favorites: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusCreated, map[string]string{
		"message": "Service added to favorites",
	})
}

func (s *SubsServer) DeleteFavorites(w http.ResponseWriter, r *http.Request) {
	var req api.FavoriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"error": "invalid JSON",
		})
		return
	}

	// Проверка прав доступа: пользователь может удалять из избранного только свои записи
	if !checkUserAccess(r.Context(), req.UserId) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	err := s.DeleteServiceFromFavoritesUC.Delete(r.Context(), req.UserId, int(req.ServiceId))
	if err != nil {
		s.logger.Error("failed to delete service from favorites", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to delete service from favorites: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusNoContent, nil)
}

func (s *SubsServer) GetFavoritesUserUserId(w http.ResponseWriter, r *http.Request, userID types.UUID) {
	// Проверка прав доступа: пользователь может просматривать только свои избранные
	if !checkUserAccess(r.Context(), userID) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	serviceIDs, err := s.ListUserFavoritesUC.List(r.Context(), userID)
	if err != nil {
		s.logger.Error("failed to list user favorites", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to list user favorites: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, map[string][]int{"service_ids": serviceIDs})
}

func (s *SubsServer) GetFavoritesServiceServiceId(w http.ResponseWriter, r *http.Request, serviceId int) {
	// Только администратор может просматривать, кто добавил сервис в избранное
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	userIDs, err := s.ListFavoritesByServiceUC.List(r.Context(), serviceId)
	if err != nil {
		s.logger.Error("failed to list favorites by service", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to list favorites by service: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, map[string][]uuid.UUID{"user_ids": userIDs})
}

func (s *SubsServer) PostUsers(w http.ResponseWriter, r *http.Request) {
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	var req api.User
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid json",
		})
		return
	}

	dto := usecase.UserDTO{
		UserID:       req.UserId,
		Email:        req.Email,
		Password:     req.Password,
		UserName:     req.UserName,
		Age:          int(req.Age),
		Balance:      int(req.Balance),
		ReferralCode: req.ReferralCode,
	}

	userID, err := s.CreateUserUC.NewUser(r.Context(), dto)
	if err != nil {
		if errors.Is(err, domain.ErrUserAlreadyExists) {
			utils.MakeResponse(w, http.StatusConflict, map[string]string{
				"message": "user already exists",
			})
			return
		}
		s.logger.Error("failed to create user", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to create user: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusCreated, map[string]string{
		"message": fmt.Sprintf("new user_id: %s", userID),
		"user_id": userID.String(),
	})
}

func (s *SubsServer) GetUsersUserId(w http.ResponseWriter, r *http.Request, userID types.UUID) {
	// Проверка прав доступа: пользователь может просматривать только свои данные, админ — любые
	if !checkUserAccess(r.Context(), userID) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	dto, err := s.GetUserUC.UserByID(r.Context(), userID)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "user not found",
			})
			return
		}
		s.logger.Error("failed to get user", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to get user: " + err.Error(),
		})
		return
	}

	resp := api.UserResponse{
		UserId:       dto.UserID,
		Email:        dto.Email,
		UserName:     dto.UserName,
		Age:          int(dto.Age),
		Balance:      int(dto.Balance),
		ReferralCode: dto.ReferralCode,
	}
	utils.MakeResponse(w, http.StatusOK, resp)
}

func (s *SubsServer) PostSubscriptionsPurchase(w http.ResponseWriter, r *http.Request) {
	var req api.PurchaseSubscriptionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid json",
		})
		return
	}

	// Проверка прав доступа: пользователь может покупать подписки только для себя
	if !checkUserAccess(r.Context(), req.UserId) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	dto := usecase.PurchaseSubscriptionDTO{
		UserID:       req.UserId,
		ServiceName:  req.ServiceName,
		PlanID:       int(req.PlanId),
		Price:        int(req.Price),
		DurationDays: int(req.DurationDays),
	}

	subID, err := s.PurchaseSubscriptionUC.Purchase(r.Context(), dto)
	if err != nil {
		if errors.Is(err, domain.ErrInsufficientBalance) {
			utils.MakeResponse(w, http.StatusPaymentRequired, map[string]string{
				"message": "insufficient balance",
			})
			return
		}
		if errors.Is(err, domain.ErrUserNotFound) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "user not found",
			})
			return
		}
		s.logger.Error("failed to purchase subscription", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to purchase subscription: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, map[string]string{
		"message": fmt.Sprintf("subscription purchased successfully, sub_id: %d", subID),
	})
}

// PutPromocodesId updates an existing promocode
func (s *SubsServer) PutPromocodesId(w http.ResponseWriter, r *http.Request, id int) {
	// Только администратор может обновлять промокоды
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	var req struct {
		ServiceID    int     `json:"service_id"`
		Value        string  `json:"value"`
		PlanID       *int    `json:"plan_id,omitempty"`
		SubID        *int    `json:"sub_id,omitempty"`
		ExpiresAt    *string `json:"expires_at,omitempty"`
		Discount     int     `json:"discount"`
		MaxUses      int     `json:"max_uses"`
		CurUses      int     `json:"cur_uses"`
		Status       string  `json:"status"`
		DurationDays int     `json:"duration_days"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid JSON",
		})
		return
	}

	var expiresAt time.Time
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil {
			utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
				"message": "invalid expires_at format, use RFC3339",
			})
			return
		}
		expiresAt = t
	}

	status, err := domain.NewPromocodeStatus(req.Status)
	if err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid status: " + err.Error(),
		})
		return
	}

	input := usecase.UpdatePromocodeInput{
		ID:           domain.PromocodeID(id),
		ServiceID:    req.ServiceID,
		Value:        req.Value,
		PlanID:       req.PlanID,
		SubID:        req.SubID,
		ExpiresAt:    expiresAt,
		Discount:     req.Discount,
		MaxUses:      req.MaxUses,
		CurUses:      req.CurUses,
		Status:       status,
		DurationDays: req.DurationDays,
	}

	err = s.UpdatePromocodeUC.Update(r.Context(), input)
	if err != nil {
		if errors.Is(err, domain.ErrPromocodeNotFound) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "promocode not found",
			})
			return
		}
		s.logger.Error("failed to update promocode", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to update promocode: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, map[string]string{
		"message": "promocode updated successfully",
	})
}

// PostSubscriptionsIdApplyPromocode applies a promocode to a subscription
func (s *SubsServer) PostSubscriptionsIdApplyPromocode(w http.ResponseWriter, r *http.Request, id int) {
	// Получаем подписку, чтобы проверить права доступа
	subDTO, err := s.GetSubUC.SubByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "subscription not found",
			})
			return
		}
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to get subscription: " + err.Error(),
		})
		return
	}

	// Проверка прав доступа: пользователь может применять промокод только к своим подпискам, админ — к любым
	if !checkUserAccess(r.Context(), subDTO.UserID) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	var req struct {
		Promocode string `json:"promocode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid JSON",
		})
		return
	}

	input := usecase.ApplyPromocodeInput{
		SubscriptionID: id,
		PromocodeValue: req.Promocode,
	}

	output, err := s.ApplyPromocodeUC.Apply(r.Context(), input)
	if err != nil {
		s.writeApplyPromocodeError(w, err)
		return
	}

	utils.MakeResponse(w, http.StatusOK, map[string]any{
		"message":          output.Message,
		"discount_applied": output.DiscountApplied,
		"new_price":        output.NewPrice,
	})
}

// writeApplyPromocodeError маппит ошибки юзкейса ApplyPromocode в HTTP-ответ (ЛР №7).
func (s *SubsServer) writeApplyPromocodeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrSubscriptionNotFound):
		utils.MakeResponse(w, http.StatusNotFound, map[string]string{
			"message": "subscription not found",
		})
	case errors.Is(err, domain.ErrPromocodeNotFound):
		utils.MakeResponse(w, http.StatusNotFound, map[string]string{
			"message": "promocode not found",
		})
	case errors.Is(err, domain.ErrPromocodeNotActive),
		errors.Is(err, domain.ErrPromocodeExpired),
		errors.Is(err, domain.ErrPromocodeMaxUsesReached),
		errors.Is(err, domain.ErrPromocodeNotApplicable):
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": err.Error(),
		})
	default:
		s.logger.Error("failed to apply promocode", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to apply promocode: " + err.Error(),
		})
	}
}

// GetStatsOverview returns system overview statistics
func (s *SubsServer) GetStatsOverview(w http.ResponseWriter, r *http.Request) {
	// Проверка прав доступа: только аналитик может просматривать статистику
	authRole, ok := UserRoleFromContext(r.Context())
	if !ok {
		// нет аутентификации — запрещаем
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}
	if authRole != domain.RoleAnalyst {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	view := r.URL.Query().Get("view")
	if view == "" {
		view = "subscriptions" // значение по умолчанию
	}

	var output any
	var err error

	switch view {
	case "subscriptions":
		output, err = s.StatsOverviewUC.GetOverview(r.Context())
	case "referrals":
		output, err = s.StatsOverviewUC.GetReferralOverview(r.Context())
	default:
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"error": "invalid view parameter, allowed values: subscriptions, referrals",
		})
		return
	}

	if err != nil {
		s.logger.Error("failed to get stats overview", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to get stats overview: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, output)
}

func (s *SubsServer) GetSubscriptionsId(w http.ResponseWriter, r *http.Request, id int) {
	dto, err := s.GetSubUC.SubByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "subscription not found",
			})
			return
		}
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to get subscription: " + err.Error(),
		})
		return
	}

	// Проверка прав доступа: пользователь может просматривать только свои подписки, админ — любые
	if !checkUserAccess(r.Context(), dto.UserID) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	sub := api.Subscription{
		ServiceName: dto.ServiceName,
		Price:       int64(dto.Price),
		UserId:      dto.UserID,
		SubType:     (*api.SubscriptionType)(&dto.SubType),
		StartDate:   dto.StartDate.Format("01-2006"),
	}
	if !dto.EndDate.IsZero() {
		endDate := dto.EndDate.Format("01-2006")
		sub.EndDate = &endDate
	}

	utils.MakeResponse(w, http.StatusOK, sub)
}

func (s *SubsServer) PutSubscriptionsId(w http.ResponseWriter, r *http.Request, id int) {
	var req api.Subscription
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid json",
		})
		return
	}

	// Convert from API model to DTO
	var uID uuid.UUID
	if req.UserId != uuid.Nil {
		uID = req.UserId
	} else {
		uID = uuid.Nil
	}

	// Проверка прав доступа на создание подписки для данного пользователя
	if uID != uuid.Nil && !checkUserAccess(r.Context(), uID) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	stDate, err := time.Parse("01-2006", req.StartDate)
	if err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid start date: " + err.Error(),
		})
		return
	}

	var enDate time.Time
	if req.EndDate != nil {
		enDate, err = time.Parse("01-2006", *req.EndDate)
		if err != nil {
			utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
				"message": "invalid end date: " + err.Error(),
			})
			return
		}
	} else {
		// Use zero date as default
		enDate = time.Time{}
	}

	dto := usecase.SubscriptionDTO{
		SubID:       0,
		UserID:      uID,
		ServiceName: req.ServiceName,
		Price:       int(req.Price),
		SubType:     string(*req.SubType),
		StartDate:   stDate,
		EndDate:     enDate,
	}

	err = s.UpdateSubUC.UpdateSub(r.Context(), id, dto)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "subscription not found",
			})
			return
		}
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to update subscription: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, map[string]string{
		"message": "subscription updated successfully",
	})
}

// resolveTotalCostsUser проверяет права на запрос общей стоимости (ЛР №7):
// пользователь — только свои данные, запрос без UserID (общий) — только админ.
// Возвращает (userID, http-код, сообщение); код 0 — доступ разрешён.
func resolveTotalCostsUser(ctx context.Context, filterUserID *uuid.UUID) (uuid.UUID, int, string) {
	if filterUserID == nil {
		// Если фильтр не содержит UserID, то запрос общий — разрешаем только администратору
		if !checkAdminAccess(ctx) {
			return uuid.Nil, http.StatusForbidden, "access denied"
		}
		return uuid.Nil, 0, ""
	}
	// Пользователь может запрашивать только свои данные
	if !checkUserAccess(ctx, *filterUserID) {
		return *filterUserID, http.StatusForbidden, "access denied"
	}
	return *filterUserID, 0, ""
}

// parseTotalCostsDates парсит период статистики: начальная дата обязательна,
// конечная — опциональна (по умолчанию «сейчас»). Возвращает (даты, код, сообщение).
func parseTotalCostsDates(startRaw string, endRaw *string) (time.Time, time.Time, int, string) {
	startDate, err := time.Parse("01-2006", startRaw)
	if err != nil {
		return time.Time{}, time.Time{}, http.StatusBadRequest, "invalid start date: " + err.Error()
	}
	endDate := time.Now()
	if endRaw != nil {
		endDate, err = time.Parse("01-2006", *endRaw)
		if err != nil {
			return time.Time{}, time.Time{}, http.StatusBadRequest, "invalid end date: " + err.Error()
		}
	}
	return startDate, endDate, 0, ""
}

func (s *SubsServer) PostTotalCosts(w http.ResponseWriter, r *http.Request) {
	var req api.PostTotalCostsJSONRequestBody
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"message": "invalid json",
		})
		return
	}

	// Проверка прав доступа и парсинг дат — в хелперах (ЛР №7)
	userID, code, msg := resolveTotalCostsUser(r.Context(), req.Filter.UserId)
	if code != 0 {
		utils.MakeResponse(w, code, map[string]string{"message": msg})
		return
	}

	startDate, endDate, code, msg := parseTotalCostsDates(req.StartDate, req.EndDate)
	if code != 0 {
		utils.MakeResponse(w, code, map[string]string{"message": msg})
		return
	}

	var subType string
	if req.Filter.SubType != nil {
		subType = string(*req.Filter.SubType)
	}

	dto := usecase.SubsFilterDTO{
		StartDate:   startDate,
		EndDate:     endDate,
		UserID:      userID,
		ServiceName: req.Filter.ServiceName,
		SubType:     subType,
	}

	sum, subs, err := s.TotalCostsUC.TotalCosts(r.Context(), dto)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "subscriptions not found",
			})
			return
		}
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to get total costs: " + err.Error(),
		})
		return
	}

	// Extract sub IDs
	int64SubIDs := make([]int64, len(subs))
	subscriptions := make([]map[string]any, len(subs))
	for i, sub := range subs {
		int64SubIDs[i] = int64(sub.SubID)
		// Calculate duration months and total cost for period (simplified)
		durationMonths := 0
		totalCostForPeriod := 0
		// TODO: implement proper calculation
		subscriptions[i] = map[string]any{
			"sub_id":                int64(sub.SubID),
			"service_name":          sub.ServiceName,
			"price":                 int64(sub.Price),
			"user_id":               sub.UserID,
			"sub_type":              sub.SubType.String(),
			"start_date":            sub.StartDate.Format("01-2006"),
			"end_date":              sub.EndDate.Format("01-2006"),
			"duration_months":       durationMonths,
			"total_cost_for_period": totalCostForPeriod,
		}
	}

	response := map[string]any{
		"total_sum":     int64(sum),
		"sub_ids":       int64SubIDs,
		"subscriptions": subscriptions,
	}
	utils.MakeResponse(w, http.StatusOK, response)
}

// Promocode handlers

func (s *SubsServer) PostPromocodes(w http.ResponseWriter, r *http.Request) {
	// Только администратор может создавать промокоды
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	var req struct {
		ServiceID    int     `json:"service_id"`
		Value        string  `json:"value"`
		PlanID       *int    `json:"plan_id,omitempty"`
		SubID        *int    `json:"sub_id,omitempty"`
		ExpiresAt    *string `json:"expires_at,omitempty"`
		Discount     int     `json:"discount"`
		MaxUses      int     `json:"max_uses"`
		DurationDays int     `json:"duration_days"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"error": "invalid JSON",
		})
		return
	}

	var expiresAt time.Time
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil {
			utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
				"error": "invalid expires_at format, use RFC3339",
			})
			return
		}
		expiresAt = t
	}

	input := usecase.CreatePromocodeInput{
		ServiceID:    req.ServiceID,
		Value:        req.Value,
		PlanID:       req.PlanID,
		SubID:        req.SubID,
		ExpiresAt:    expiresAt,
		Discount:     req.Discount,
		MaxUses:      req.MaxUses,
		DurationDays: req.DurationDays,
	}

	id, err := s.CreatePromocodeUC.Create(r.Context(), input)
	if err != nil {
		s.logger.Error("failed to create promocode", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to create promocode: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusCreated, map[string]any{
		"promocode_id": id,
		"message":      "promocode created successfully",
	})
}

func (s *SubsServer) GetPromocodes(w http.ResponseWriter, r *http.Request, params api.GetPromocodesParams) {
	// Аналитик не может просматривать промокоды
	if checkAnalystAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	// Преобразовать параметры API в фильтр юзкейса
	filter := usecase.PromocodeFilter{}
	applyPromocodeSimpleFilters(params, &filter)
	if params.Status != nil {
		status, err := domain.NewPromocodeStatus(string(*params.Status))
		if err != nil {
			utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
				"error": "invalid status value",
			})
			return
		}
		filter.Status = &status
	}
	if params.DiscountMin != nil {
		filter.DiscountMin = params.DiscountMin
	}
	if params.DiscountMax != nil {
		filter.DiscountMax = params.DiscountMax
	}
	if params.ExpiresBefore != nil {
		filter.ExpiresBefore = params.ExpiresBefore
	}
	if params.ExpiresAfter != nil {
		filter.ExpiresAfter = params.ExpiresAfter
	}
	if params.CodeContains != nil {
		filter.CodeContains = params.CodeContains
	}

	promocodes, err := s.GetFilteredPromocodesUC.GetFiltered(r.Context(), filter)
	if err != nil {
		s.logger.Error("failed to get filtered promocodes", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to get promocodes: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, promocodes)
}

// applyPromocodeSimpleFilters копирует простые nullable-параметры API в фильтр юзкейса.
// Выделено в хелпер, чтобы не раздувать цикломатическую сложность хендлера (ЛР №7).
func applyPromocodeSimpleFilters(params api.GetPromocodesParams, f *usecase.PromocodeFilter) {
	f.ServiceID = params.ServiceId
	f.PlanID = params.PlanId
	f.SubID = params.SubId
	f.DiscountMin = params.DiscountMin
	f.DiscountMax = params.DiscountMax
	f.ExpiresBefore = params.ExpiresBefore
	f.ExpiresAfter = params.ExpiresAfter
	f.CodeContains = params.CodeContains
}

func (s *SubsServer) GetPromocodesId(w http.ResponseWriter, r *http.Request, id int) {
	// Аналитик не может просматривать промокоды
	if checkAnalystAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	promocode, err := s.GetPromocodeUC.ByID(r.Context(), domain.PromocodeID(id))
	if err != nil {
		if errors.Is(err, domain.ErrPromocodeNotFound) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"error": "promocode not found",
			})
			return
		}
		s.logger.Error("failed to get promocode", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to get promocode: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, promocode)
}

func (s *SubsServer) DeletePromocodesId(w http.ResponseWriter, r *http.Request, id int) {
	// Только администратор может удалять промокоды
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	err := s.DeletePromocodeUC.Delete(r.Context(), domain.PromocodeID(id))
	if err != nil {
		if errors.Is(err, domain.ErrPromocodeNotFound) || errors.Is(err, domain.ErrNoPromocodesDeleted) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "promocode not found",
			})
			return
		}
		s.logger.Error("failed to delete promocode", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to delete promocode: " + err.Error(),
		})
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *SubsServer) GetPromocodesCodeCode(w http.ResponseWriter, r *http.Request, code string) {
	// Аналитик не может просматривать промокоды
	if checkAnalystAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	promocode, err := s.GetPromocodeUC.ByCode(r.Context(), code)
	if err != nil {
		if errors.Is(err, domain.ErrPromocodeNotFound) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"error": "promocode not found",
			})
			return
		}
		s.logger.Error("failed to get promocode", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to get promocode: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, promocode)
}

// Subscription plan handlers

func (s *SubsServer) PostSubscriptionPlans(w http.ResponseWriter, r *http.Request) {
	// Только администратор может создавать планы подписок
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	var req struct {
		ServiceID    int    `json:"service_id"`
		Name         string `json:"name"`
		DurationDays int    `json:"duration_days"`
		Price        int64  `json:"price"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"error": "invalid JSON",
		})
		return
	}

	input := usecase.CreateSubscriptionPlanInput{
		ServiceID:    req.ServiceID,
		Name:         req.Name,
		DurationDays: req.DurationDays,
		Price:        int(req.Price),
	}

	id, err := s.CreateSubscriptionPlanUC.Create(r.Context(), input)
	if err != nil {
		s.logger.Error("failed to create subscription plan", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to create subscription plan: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusCreated, map[string]any{
		"plan_id": id,
		"message": "subscription plan created successfully",
	})
}

func (s *SubsServer) GetSubscriptionPlans(w http.ResponseWriter, r *http.Request, params api.GetSubscriptionPlansParams) {
	// Аналитик не может просматривать планы подписок
	if checkAnalystAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	// Преобразовать параметры API в фильтр юзкейса
	filter := usecase.SubscriptionPlanFilter{}

	if params.ServiceId != nil {
		filter.ServiceID = params.ServiceId
	}
	if params.NameContains != nil {
		filter.NameContains = params.NameContains
	}
	if params.PriceMin != nil {
		filter.PriceMin = params.PriceMin
	}
	if params.PriceMax != nil {
		filter.PriceMax = params.PriceMax
	}
	if params.DurationDaysMin != nil {
		filter.DurationDaysMin = params.DurationDaysMin
	}
	if params.DurationDaysMax != nil {
		filter.DurationDaysMax = params.DurationDaysMax
	}

	plans, err := s.GetFilteredSubscriptionPlansUC.GetFiltered(r.Context(), filter)
	if err != nil {
		s.logger.Error("failed to get filtered subscription plans", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to get subscription plans: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, plans)
}

func (s *SubsServer) GetSubscriptionPlansId(w http.ResponseWriter, r *http.Request, id int) {
	// Аналитик не может просматривать планы подписок
	if checkAnalystAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	plan, err := s.GetSubscriptionPlanUC.ByID(r.Context(), domain.PlanID(id))
	if err != nil {
		if errors.Is(err, domain.ErrSubscriptionPlanNotFound) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"error": "subscription plan not found",
			})
			return
		}
		s.logger.Error("failed to get subscription plan", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to get subscription plan: " + err.Error(),
		})
		return
	}

	dto := usecase.SubscriptionPlanToDTO(plan)
	utils.MakeResponse(w, http.StatusOK, dto)
}

func (s *SubsServer) PutSubscriptionPlansId(w http.ResponseWriter, r *http.Request, id int) {
	// Только администратор может обновлять планы подписок
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"error": "access denied",
		})
		return
	}

	var req struct {
		ServiceID    int    `json:"service_id"`
		Name         string `json:"name"`
		DurationDays int    `json:"duration_days"`
		Price        int64  `json:"price"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.MakeResponse(w, http.StatusBadRequest, map[string]string{
			"error": "invalid JSON",
		})
		return
	}

	input := usecase.UpdateSubscriptionPlanInput{
		ID:           domain.PlanID(id),
		ServiceID:    req.ServiceID,
		Name:         req.Name,
		DurationDays: req.DurationDays,
		Price:        int(req.Price),
	}

	err := s.UpdateSubscriptionPlanUC.Update(r.Context(), input)
	if err != nil {
		if errors.Is(err, domain.ErrSubscriptionPlanNotFound) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"error": "subscription plan not found",
			})
			return
		}
		s.logger.Error("failed to update subscription plan", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "failed to update subscription plan: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusOK, map[string]string{
		"message": "subscription plan updated successfully",
	})
}

func (s *SubsServer) DeleteSubscriptionPlansId(w http.ResponseWriter, r *http.Request, id int) {
	// Только администратор может удалять планы подписок
	if !checkAdminAccess(r.Context()) {
		utils.MakeResponse(w, http.StatusForbidden, map[string]string{
			"message": "access denied",
		})
		return
	}

	err := s.DeleteSubscriptionPlanUC.Delete(r.Context(), domain.PlanID(id))
	if err != nil {
		if errors.Is(err, domain.ErrSubscriptionPlanNotFound) {
			utils.MakeResponse(w, http.StatusNotFound, map[string]string{
				"message": "subscription plan not found",
			})
			return
		}
		s.logger.Error("failed to delete subscription plan", "error", err)
		utils.MakeResponse(w, http.StatusInternalServerError, map[string]string{
			"message": "failed to delete subscription plan: " + err.Error(),
		})
		return
	}

	utils.MakeResponse(w, http.StatusNoContent, nil)
}
