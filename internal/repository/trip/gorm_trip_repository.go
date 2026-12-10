package trip_repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	config "github.com/Neratus/geoguide/internal/repository/config"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type TripModel struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey"`
	Title     string     `gorm:"type:varchar(255);not null"`
	StartDate time.Time  `gorm:"type:date;not null"`
	EndDate   time.Time  `gorm:"type:date;not null"`
	Budget    *float64   `gorm:"type:numeric"`
	Status    *string    `gorm:"type:varchar(50)"`
	Notes     *string    `gorm:"type:text"`
	CreatedAt time.Time  `gorm:"type:timestamp;not null"`
	UserID    uuid.UUID  `gorm:"type:uuid;not null"`
	ImageID   *uuid.UUID `gorm:"type:uuid"`
}

func (TripModel) TableName() string {
	return "Trip"
}

type TripPlaceModel struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	DayNumber   int32      `gorm:"type:int;not null"`
	ArrivalTime *time.Time `gorm:"type:time"`
	DurationMin *int32     `gorm:"type:int"`
	Notes       *string    `gorm:"type:text"`
	VisitStatus *string    `gorm:"type:varchar(50)"`
	ActualCost  *float64   `gorm:"type:numeric"`
	TripID      uuid.UUID  `gorm:"type:uuid;not null"`
	PlaceID     uuid.UUID  `gorm:"type:uuid;not null"`
}

func (TripPlaceModel) TableName() string {
	return "TripPlace"
}

type GormTripRepo struct {
	DB *gorm.DB
}

func NewGormTripRepo(cfg *config.Config) (*GormTripRepo, error) {
	pgCfg := cfg.Database.Postgres
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		pgCfg.Host, pgCfg.Port, pgCfg.User, pgCfg.Password, pgCfg.DBName, pgCfg.SSLMode,
	)

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	return &GormTripRepo{DB: db}, nil
}

func (r *GormTripRepo) Close() error {
	sqlDB, err := r.DB.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func (r *GormTripRepo) Save(ctx context.Context, trip *domain.Trip) error {
	model := toTripModel(trip)
	if model.ID == uuid.Nil {
		model.ID = uuid.New()
	}
	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to save trip: %w", err)
	}
	trip.SetId(model.ID)
	return nil
}

func (r *GormTripRepo) FindByID(ctx context.Context, id domain.TripID) (*domain.Trip, error) {
	var model TripModel
	if err := r.DB.WithContext(ctx).First(&model, "id = ?", uuid.UUID(id)).Error; err != nil {
		return nil, fmt.Errorf("failed to find trip by ID: %w", err)
	}
	return toDomainTripGorm(&model)
}

func (r *GormTripRepo) FindByUser(ctx context.Context, userID domain.UserID) ([]*domain.Trip, error) {
	var models []TripModel
	if err := r.DB.WithContext(ctx).Where("user_id = ?", uuid.UUID(userID)).Order("start_date DESC").Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find trip by user: %w", err)
	}
	result := make([]*domain.Trip, 0, len(models))
	for i := range models {
		trip, err := toDomainTripGorm(&models[i])
		if err != nil {
			return nil, err
		}
		result = append(result, trip)
	}
	return result, nil
}

func (r *GormTripRepo) Update(ctx context.Context, trip *domain.Trip) error {
	model := toTripModel(trip)
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update trip: %w", err)
	}
	return nil
}

func (r *GormTripRepo) Delete(ctx context.Context, id domain.TripID) error {
	if err := r.DB.WithContext(ctx).Delete(&TripModel{}, "id = ?", uuid.UUID(id)).Error; err != nil {
		return fmt.Errorf("failed to delete trip: %w", err)
	}
	return nil
}

func (r *GormTripRepo) GetTripStatisticsReport(ctx context.Context, limit int, dateFrom, dateTo string) ([]domain.TripStatData, error) {
	var rows []struct {
		ID          uuid.UUID
		Title       string
		UserID      uuid.UUID
		StartDate   time.Time
		EndDate     time.Time
		PlacesCount int64
		TotalCost   float64
	}

	query := r.DB.WithContext(ctx).Table("Trip t").
		Select(`t.id, t.title, t.user_id, t.start_date, t.end_date, 
				COALESCE(tp.places_count, 0)::bigint AS places_count, 
				COALESCE(tp.total_cost, 0)::numeric AS total_cost`).
		Joins(`LEFT JOIN (
			SELECT trip_id, COUNT(*) AS places_count, SUM(COALESCE(actual_cost, 0)) AS total_cost 
			FROM "TripPlace" 
			GROUP BY trip_id
		) tp ON tp.trip_id = t.id`)

	if dateFrom != "" {
		query = query.Where("t.start_date >= ?", dateFrom)
	}
	if dateTo != "" {
		query = query.Where("t.end_date <= ?", dateTo)
	}

	query = query.Order("t.start_date DESC").Limit(limit)

	if err := query.Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to get trip statistics report: %w", err)
	}

	result := make([]domain.TripStatData, 0, len(rows))
	for _, row := range rows {
		result = append(result, domain.TripStatData{
			TripID:      row.ID,
			Title:       row.Title,
			UserID:      row.UserID,
			StartDate:   row.StartDate,
			EndDate:     row.EndDate,
			PlacesCount: int(row.PlacesCount),
			TotalCost:   row.TotalCost,
		})
	}
	return result, nil
}

func (r *GormTripRepo) AddPlace(ctx context.Context, tripID domain.TripID, placeID domain.PlaceID, dayNumber int, arrivalTime *time.Time, durationMin int, notes string) error {
	model := TripPlaceModel{
		ID:          uuid.New(),
		TripID:      uuid.UUID(tripID),
		PlaceID:     uuid.UUID(placeID),
		DayNumber:   int32(dayNumber),
		ArrivalTime: arrivalTime,
		DurationMin: ptrInt32(int32(durationMin)),
		Notes:       ptrString(notes),
		VisitStatus: ptrString(string(domain.TripPlaceStatusPlanned)),
	}
	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to add place to trip: %w", err)
	}
	return nil
}

func (r *GormTripRepo) RemovePlace(ctx context.Context, tripID domain.TripID, placeID domain.PlaceID) error {
	if err := r.DB.WithContext(ctx).Where("trip_id = ? AND place_id = ?", uuid.UUID(tripID), uuid.UUID(placeID)).Delete(&TripPlaceModel{}).Error; err != nil {
		return fmt.Errorf("failed to remove place from trip: %w", err)
	}
	return nil
}

func (r *GormTripRepo) GetPlaces(ctx context.Context, tripID domain.TripID) ([]*domain.TripPlace, error) {
	var models []TripPlaceModel
	if err := r.DB.WithContext(ctx).Where("trip_id = ?", uuid.UUID(tripID)).Order("day_number, arrival_time").Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to get trip places: %w", err)
	}
	result := make([]*domain.TripPlace, 0, len(models))
	for i := range models {
		place, err := toDomainTripGormPlaceGorm(&models[i])
		if err != nil {
			return nil, err
		}
		result = append(result, place)
	}
	return result, nil
}

func (r *GormTripRepo) UpdateTripPlace(ctx context.Context, tripPlace *domain.TripPlace) error {
	model := TripPlaceModel{
		ID:          uuid.UUID(tripPlace.GetId()),
		DayNumber:   int32(tripPlace.GetDayNumber()),
		ArrivalTime: tripPlace.GetArrivalTime(),
		DurationMin: ptrInt32(int32(tripPlace.GetDurationMin())),
		Notes:       ptrString(tripPlace.GetNotes()),
		VisitStatus: ptrString(string(tripPlace.GetVisitStatus())),
		ActualCost:  ptrFloat64(tripPlace.GetActualCost()),
	}
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update trip place: %w", err)
	}
	return nil
}

func toTripModel(trip *domain.Trip) *TripModel {
	model := &TripModel{
		ID: trip.GetId(), Title: trip.GetTitle(), StartDate: trip.GetStartDate(),
		EndDate: trip.GetEndDate(), UserID: trip.GetUserID(),
	}
	if budget := trip.GetBudget(); budget > 0 {
		model.Budget = &budget
	}
	if status := trip.GetStatus(); status != "" {
		model.Status = &status
	}
	if notes := trip.GetNotes(); notes != "" {
		model.Notes = &notes
	}
	if img := trip.GetImageID(); img != uuid.Nil {
		model.ImageID = &img
	}
	return model
}

func toDomainTripGorm(model *TripModel) (*domain.Trip, error) {
	if model == nil {
		return nil, errors.New("trip model is nil")
	}
	var budget float64
	if model.Budget != nil {
		budget = *model.Budget
	}
	var status string
	if model.Status != nil {
		status = *model.Status
	}
	var notes string
	if model.Notes != nil {
		notes = *model.Notes
	}
	var imageID uuid.UUID
	if model.ImageID != nil {
		imageID = *model.ImageID
	}

	return domain.NewTripFromDB(
		model.ID, model.Title, model.StartDate, model.EndDate, model.CreatedAt,
		budget, status, notes, model.UserID, imageID,
	), nil
}

func toDomainTripGormPlaceGorm(model *TripPlaceModel) (*domain.TripPlace, error) {
	if model == nil {
		return nil, errors.New("trip place model is nil")
	}
	var actualCost float64
	if model.ActualCost != nil {
		actualCost = *model.ActualCost
	}
	var durationMin int
	if model.DurationMin != nil {
		durationMin = int(*model.DurationMin)
	}
	var notes, visitStatus string
	if model.Notes != nil {
		notes = *model.Notes
	}
	if model.VisitStatus != nil {
		visitStatus = *model.VisitStatus
	} else {
		visitStatus = string(domain.TripPlaceStatusPlanned)
	}

	return domain.NewTripPlaceFromDB(
		model.ID, int(model.DayNumber), model.ArrivalTime, durationMin,
		notes, visitStatus, actualCost, model.TripID, model.PlaceID,
	), nil
}

func ptrString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func ptrInt32(i int32) *int32 {
	return &i
}

func ptrFloat64(f float64) *float64 {
	return &f
}
