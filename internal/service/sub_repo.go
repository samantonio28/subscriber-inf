// Package service — реализация репозиториев и внешних сервисов
// (PostgreSQL, Redis, SMTP) поверх интерфейсов доменного слоя.
package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/samantonio28/subscriber-inf/internal/domain"
	"github.com/samantonio28/subscriber-inf/internal/tracing"
	"github.com/samantonio28/subscriber-inf/pkg/utils"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type SubRepo struct {
	p PgPool
}

func NewSubRepo(p PgPool) (domain.SubscriptionRepository, error) {
	if p == nil {
		return nil, domain.ErrInvalidSubRepo
	}
	return &SubRepo{p: p}, nil
}

const (
	GetSubByID = `
SELECT s.sub_id, s.user_id, s.plan_id, s.promocode_id, s.price, s.sub_type, s.start_date, s.end_date,
       sv.service_name
FROM subscriptions s
LEFT JOIN subscription_plans sp ON s.plan_id = sp.plan_id
LEFT JOIN services sv ON sp.service_id = sv.service_id
WHERE s.sub_id = $1;
`
	GetServiceNameByID = `
SELECT service_name FROM services WHERE service_id = $1;
`
	GetSubByUserID = `
SELECT sub_id FROM subscriptions WHERE user_id = $1;
`
	PutServiceName = `
INSERT INTO services (service_name)
VALUES ($1)
ON CONFLICT (service_name) DO UPDATE SET service_name = EXCLUDED.service_name
RETURNING service_id;
`
	PutSub = `
INSERT INTO subscriptions
(user_id, plan_id, promocode_id, price, sub_type, start_date, end_date)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING sub_id;
`
	DeleteSub = `
DELETE FROM subscriptions WHERE sub_id = $1;
`
	// unused
	GetAllData = `
SELECT
    us.sub_id,
    us.user_id,
    s.service_name,
    sub.price,
    sub.start_date,
    sub.end_date
FROM
    users_subs us
LEFT JOIN
    subscriptions sub ON us.sub_id = sub.sub_id
LEFT JOIN
    services s ON sub.service_id = s.service_id
ORDER BY
    us.sub_id;
`
)

func (s *SubRepo) Sub(ctx context.Context, subID domain.SubID) (domain.Subscription, error) {
	// ЛР №6: спан чтения одной подписки (вложен в UserSubs при переборе)
	ctx, span := tracing.StartSpan(ctx, "repo.subs.Sub",
		trace.WithAttributes(attribute.Int("sub_id", int(subID))))
	defer func() { tracing.EndSpan(span, nil) }()

	tx, err := s.p.Begin(ctx)
	if err != nil {
		return domain.Subscription{}, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			log.Printf("failed to rollback transaction: %v", err)
		}
	}()

	var sub domain.Subscription
	var subType string
	var enDate pgtype.Date
	var promocodeID pgtype.Int4
	if err := tx.QueryRow(ctx, GetSubByID, int(subID)).Scan(
		&sub.SubID,
		&sub.UserID,
		&sub.PlanID,
		&promocodeID,
		&sub.Price,
		&subType,
		&sub.StartDate,
		&enDate,
		&sub.ServiceName,
	); err != nil {
		return domain.Subscription{}, err
	}
	subtype, err := domain.NewSubscriptionType(subType)
	if err != nil {
		return domain.Subscription{}, err
	}
	sub.SubType = *subtype

	if enDate.Valid {
		sub.EndDate = enDate.Time
	}
	if promocodeID.Valid {
		p := int(promocodeID.Int32)
		sub.PromocodeID = &p
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.Subscription{}, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return sub, nil
}

func (s *SubRepo) UserSubs(ctx context.Context, userID uuid.UUID) ([]domain.Subscription, error) {
	// ЛР №6: спан запроса к БД под спаном юзкейса
	ctx, span := tracing.StartSpan(ctx, "repo.subs.UserSubs",
		trace.WithAttributes(attribute.String("user_id", userID.String())))
	defer func() { tracing.EndSpan(span, nil) }()

	res := make([]domain.Subscription, 0, 1)
	rows, err := s.p.Query(ctx, GetSubByUserID, userID)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var subID int
		if err := rows.Scan(&subID); err != nil {
			return nil, err
		}

		sub, err := s.Sub(ctx, domain.SubID(subID))
		if err != nil {
			return nil, err
		}
		res = append(res, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows error: %w", err)
	}
	return res, nil
}

func (s *SubRepo) StoreSub(ctx context.Context, sub domain.Subscription) (domain.SubID, error) {

	// ЛР №6: спан уровня репозитория/юзкейса (вложен в спан HTTP-запроса)
	ctx, span := tracing.StartSpan(ctx, "repo.subs.StoreSub")
	defer func() { tracing.EndSpan(span, nil) }()
	tx, err := s.p.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			log.Printf("failed to rollback transaction: %v", err)
		}
	}()

	var subID int
	var enDateOrNil any = sub.EndDate
	if sub.EndDate.IsZero() {
		enDateOrNil = nil
	}
	var promoIDOrNil any = sub.PromocodeID
	if sub.PromocodeID == nil {
		promoIDOrNil = nil
	}
	if err := tx.QueryRow(ctx, PutSub, sub.UserID, sub.PlanID, promoIDOrNil, sub.Price, sub.SubType.String(), sub.StartDate, enDateOrNil).Scan(&subID); err != nil {
		return 0, fmt.Errorf("failed to insert sub: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("failed to commit transaction: %w", err)
	}
	return domain.SubID(subID), nil
}

func (s *SubRepo) UpdateSub(ctx context.Context, sub domain.Subscription) error {

	// ЛР №6: спан уровня репозитория/юзкейса (вложен в спан HTTP-запроса)
	ctx, span := tracing.StartSpan(ctx, "repo.subs.UpdateSub")
	defer func() { tracing.EndSpan(span, nil) }()
	tx, err := s.p.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to start transaction: %w", err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			log.Printf("failed to rollback transaction: %v", err)
		}
	}()

	subToCheck, err := s.Sub(ctx, sub.SubID)
	if err != nil {
		return fmt.Errorf("sub does not exist: %w", err)
	}
	if err := validateSubUpdate(sub, subToCheck); err != nil {
		return err
	}

	query, args, argPos, err := buildUpdateSet(sub, subToCheck)
	if err != nil {
		return err
	}

	query += fmt.Sprintf(" WHERE sub_id = $%d", argPos)
	args = append(args, int(sub.SubID))

	_, err = tx.Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("fail: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("can't finish transaction: %w", err)
	}
	return nil
}

// validateSubUpdate проверяет инварианты частичного обновления подписки (ЛР №7:
// валидация вынесена из UpdateSub, чтобы не расти его цикломатическая сложность).
func validateSubUpdate(sub, subToCheck domain.Subscription) error {
	if sub.UserID == uuid.Nil {
		return fmt.Errorf("bad data: user_id cannot be nil")
	}
	if sub.UserID != subToCheck.UserID {
		return fmt.Errorf("bad data: user_id cannot be changed")
	}
	if !sub.StartDate.IsZero() && sub.StartDate.Day() != 1 {
		return fmt.Errorf("bad data: day must be 1st (start)")
	}
	return validateSubUpdateDates(sub, subToCheck)
}

// validateSubUpdateDates проверяет корректность дат обновления (ЛР №7).
func validateSubUpdateDates(sub, subToCheck domain.Subscription) error {
	if sub.EndDate.IsZero() {
		return nil
	}
	if sub.EndDate.Day() != 1 {
		return fmt.Errorf("bad data: day must be 1st (end)")
	}
	if !sub.StartDate.IsZero() && sub.EndDate.Before(sub.StartDate) ||
		sub.StartDate.IsZero() && sub.EndDate.Before(subToCheck.StartDate) {
		return fmt.Errorf("bad data: end date must be after start date")
	}
	return nil
}

// buildUpdateSet собирает динамический SET-список UPDATE только из
// непустых полей подписки. Возвращает (query, args, следующая позиция плейсхолдера).
// Выделено из UpdateSub (ЛР №7).
func buildUpdateSet(sub, subToCheck domain.Subscription) (string, []any, int, error) {
	query := `UPDATE subscriptions SET`
	args := []any{}
	argPos := 1

	type field struct {
		set   bool
		name  string
		value any
	}
	fields := []field{
		{sub.PlanID != 0, " plan_id = $%d,", sub.PlanID},
		{sub.Price > 0, " price = $%d,", sub.Price},
	}
	// *sub.PromocodeID нельзя вычислять в литерале выше: разыменование при nil — паника
	if sub.PromocodeID != nil {
		fields = append(fields, field{true, " promocode_id = $%d,", *sub.PromocodeID})
	}
	// sub_type добавляется, только если значение разбирается в валидный тип
	if subtype, err := domain.NewSubscriptionType(sub.SubType.String()); err == nil {
		fields = append(fields, field{true, " sub_type = $%d,", subtype.String()})
	}
	if !sub.StartDate.IsZero() {
		fields = append(fields, field{true, " start_date = $%d,", sub.StartDate})
	}
	if !sub.EndDate.IsZero() {
		fields = append(fields, field{true, " end_date = $%d,", sub.EndDate})
	}

	for _, f := range fields {
		if !f.set {
			continue
		}
		query += fmt.Sprintf(f.name, argPos)
		args = append(args, f.value)
		argPos++
	}

	if argPos == 1 {
		return "", nil, 0, fmt.Errorf("no arguments to update")
	}
	query = strings.TrimSuffix(query, ",")
	return query, args, argPos, nil
}

func (s *SubRepo) DeleteSub(ctx context.Context, subID domain.SubID) error {

	// ЛР №6: спан уровня репозитория/юзкейса (вложен в спан HTTP-запроса)
	ctx, span := tracing.StartSpan(ctx, "repo.subs.DeleteSub",
		trace.WithAttributes(attribute.Int("sub_id", int(subID))))
	defer func() { tracing.EndSpan(span, nil) }()
	res, err := s.p.Exec(ctx, DeleteSub, int(subID))
	if err != nil {
		return err
	}
	if r := res.RowsAffected(); r == 0 {
		return domain.ErrNoSubscriptionDeleted
	}
	return nil
}

func (s *SubRepo) SubsTotalCosts(ctx context.Context, filter domain.SubsFilter) (int, []domain.Subscription, error) {

	// ЛР №6: спан уровня репозитория/юзкейса (вложен в спан HTTP-запроса)
	ctx, span := tracing.StartSpan(ctx, "repo.subs.SubsTotalCosts")
	defer func() { tracing.EndSpan(span, nil) }()
	solve := "backend"
	switch solve {
	case "db":
		return s.subsTotalCostsDB(ctx, filter)
	case "backend":
		return s.subsTotalCostsBackend(ctx, filter)
	default:
		return 0, nil, nil
	}
}

func (s *SubRepo) subsTotalCostsBackend(ctx context.Context, filter domain.SubsFilter) (int, []domain.Subscription, error) {
	if filter.UserID == uuid.Nil || filter.StartDate.IsZero() || !filter.EndDate.IsZero() && filter.EndDate.Before(filter.StartDate) {
		return 0, nil, fmt.Errorf("user id and start date is required || end date must be after start date")
	}

	allSubs, err := s.UserSubs(ctx, filter.UserID)
	if err != nil {
		return 0, nil, fmt.Errorf("can't get user subs: %w", err)
	}

	if filter.EndDate.IsZero() {
		filter.EndDate = time.Date(time.Now().Year(), time.Now().Month(), 1, 0, 0, 0, 0, time.UTC)
	}

	// Фильтрация и расчёт периода вынесены в costForPeriod (ЛР №7)
	sumCost := 0
	subs := make([]domain.Subscription, 0, len(allSubs))
	for _, sub := range allSubs {
		cost, ok := costForPeriod(sub, filter)
		if !ok {
			continue
		}
		sumCost += cost
		subs = append(subs, sub)
	}
	return sumCost, subs, nil
}

// costForPeriod считает стоимость подписки за пересечение с фильтром.
// Возвращает (стоимость, true), если подписка проходит фильтр, иначе (0, false).
// Выделено из subsTotalCostsBackend, чтобы не расти его CCN (ЛР №7).
func costForPeriod(sub domain.Subscription, filter domain.SubsFilter) (int, bool) {
	if sub.ServiceName != filter.ServiceName ||
		filter.SubType.String() != "" && sub.SubType != filter.SubType {
		return 0, false
	}
	months := monthsOverlapped(sub, filter)
	if months < 0 {
		return 0, false
	}
	return sub.Price * months, true
}

// monthsOverlapped возвращает число месяцев пересечения подписки с периодом фильтра.
func monthsOverlapped(sub domain.Subscription, filter domain.SubsFilter) int {
	st := sub.StartDate
	en := sub.EndDate
	if st.Before(filter.StartDate) {
		st = filter.StartDate
	}
	if en.IsZero() || filter.EndDate.Before(en) {
		en = filter.EndDate
	}
	return utils.MonthToInt(en.Month()) - utils.MonthToInt(st.Month()) + 12*(en.Year()-st.Year())
}

func (s *SubRepo) subsTotalCostsDB(_ context.Context, _ domain.SubsFilter) (int, []domain.Subscription, error) {
	return 0, nil, nil
}
