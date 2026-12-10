package place_repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	config "github.com/Neratus/geoguide/internal/repository/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type PlaceModel struct {
	ID                  uuid.UUID    `gorm:"type:uuid;primaryKey"`
	Name                string       `gorm:"type:varchar(255);not null"`
	Category            string       `gorm:"type:varchar(100);not null"`
	Description         *string      `gorm:"type:text"`
	Coordinates         pgtype.Point `gorm:"type:point"`
	Address             *string      `gorm:"type:text"`
	OpeningHours        *string      `gorm:"type:text"`
	PriceInfo           *string      `gorm:"type:text"`
	AvgVisitDurationMin *int32       `gorm:"type:int"`
	AvgRating           *float64     `gorm:"type:numeric"`
	ReviewsCount        *int32       `gorm:"type:int"`
	ContactPhone        *string      `gorm:"type:text"`
	Website             *string      `gorm:"type:text"`
	CityID              uuid.UUID    `gorm:"type:uuid;not null"`
	DistrictID          *uuid.UUID   `gorm:"type:uuid"`
	ImageID             *uuid.UUID   `gorm:"type:uuid"`
}

func (PlaceModel) TableName() string {
	return "Place"
}

type ReviewModel struct {
	ID                uuid.UUID  `gorm:"type:uuid;primaryKey"`
	Rating            int32      `gorm:"type:int;not null"`
	Comment           *string    `gorm:"type:text"`
	VisitDate         time.Time  `gorm:"type:date;not null"`
	CreatedAt         time.Time  `gorm:"type:timestamp;not null"`
	IsModerated       *bool      `gorm:"type:boolean"`
	IsApproved        *bool      `gorm:"type:boolean"`
	ModerationComment *string    `gorm:"type:text"`
	UserID            uuid.UUID  `gorm:"type:uuid;not null"`
	PlaceID           uuid.UUID  `gorm:"type:uuid;not null"`
	ImageID           *uuid.UUID `gorm:"type:uuid"`
}

func (ReviewModel) TableName() string {
	return "Review"
}

type GormPlaceRepo struct {
	DB *gorm.DB
}

func NewGormPlaceRepo(cfg *config.Config) (*GormPlaceRepo, error) {
	pgCfg := cfg.Database.Postgres
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		pgCfg.Host, pgCfg.Port, pgCfg.User, pgCfg.Password, pgCfg.DBName, pgCfg.SSLMode,
	)

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	return &GormPlaceRepo{DB: db}, nil
}

func (r *GormPlaceRepo) Close() error {
	sqlDB, err := r.DB.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func (r *GormPlaceRepo) Save(ctx context.Context, place *domain.Place) error {
	model := toPlaceModel(place)
	if model.ID == uuid.Nil {
		model.ID = uuid.New()
	}
	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to save place: %w", err)
	}
	place.SetId(model.ID)
	return nil
}

func (r *GormPlaceRepo) FindByID(ctx context.Context, id domain.PlaceID) (*domain.Place, error) {
	var model PlaceModel
	if err := r.DB.WithContext(ctx).First(&model, "id = ?", uuid.UUID(id)).Error; err != nil {
		return nil, fmt.Errorf("failed to find place by ID: %w", err)
	}
	return toDomainPlaceGorm(&model)
}

func (r *GormPlaceRepo) FindByCity(ctx context.Context, cityID domain.CityID) ([]*domain.Place, error) {
	var models []PlaceModel
	if err := r.DB.WithContext(ctx).Where("city_id = ?", uuid.UUID(cityID)).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find places by city: %w", err)
	}
	result := make([]*domain.Place, 0, len(models))
	for i := range models {
		place, err := toDomainPlaceGorm(&models[i])
		if err != nil {
			return nil, err
		}
		result = append(result, place)
	}
	return result, nil
}

func (r *GormPlaceRepo) FindByCategory(ctx context.Context, category string) ([]*domain.Place, error) {
	var models []PlaceModel
	if err := r.DB.WithContext(ctx).Where("category = ?", category).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find places by category: %w", err)
	}
	result := make([]*domain.Place, 0, len(models))
	for i := range models {
		place, err := toDomainPlaceGorm(&models[i])
		if err != nil {
			return nil, err
		}
		result = append(result, place)
	}
	return result, nil
}

func (r *GormPlaceRepo) Update(ctx context.Context, place *domain.Place) error {
	model := toPlaceModel(place)
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update place: %w", err)
	}
	return nil
}

func (r *GormPlaceRepo) Delete(ctx context.Context, id domain.PlaceID) error {
	if err := r.DB.WithContext(ctx).Delete(&PlaceModel{}, "id = ?", uuid.UUID(id)).Error; err != nil {
		return fmt.Errorf("failed to delete place: %w", err)
	}
	return nil
}

func (r *GormPlaceRepo) UpdateRating(ctx context.Context, id domain.PlaceID, newAvgRating float64, newReviewsCount int) error {
	if err := r.DB.WithContext(ctx).Model(&PlaceModel{}).
		Where("id = ?", uuid.UUID(id)).
		Updates(map[string]interface{}{
			"avg_rating":    newAvgRating,
			"reviews_count": newReviewsCount,
		}).Error; err != nil {
		return fmt.Errorf("failed to update rating: %w", err)
	}
	return nil
}

func (r *GormPlaceRepo) SaveReview(ctx context.Context, review *domain.Review) error {
	model := toReviewModel(review)
	if model.ID == uuid.Nil {
		model.ID = uuid.New()
	}
	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to save review: %w", err)
	}
	review.SetId(model.ID)
	return nil
}

func (r *GormPlaceRepo) FindReviewByID(ctx context.Context, id domain.ReviewID) (*domain.Review, error) {
	var model ReviewModel
	if err := r.DB.WithContext(ctx).First(&model, "id = ?", uuid.UUID(id)).Error; err != nil {
		return nil, fmt.Errorf("failed to find review by ID: %w", err)
	}
	return toDomainReviewGorm(&model, ""), nil
}

func (r *GormPlaceRepo) FindReviewsByPlace(ctx context.Context, placeID domain.PlaceID) ([]*domain.Review, error) {
	var models []ReviewModel
	if err := r.DB.WithContext(ctx).Where("place_id = ? AND is_approved = true", uuid.UUID(placeID)).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find reviews by place: %w", err)
	}
	result := make([]*domain.Review, 0, len(models))
	for i := range models {
		result = append(result, toDomainReviewGorm(&models[i], ""))
	}
	return result, nil
}

func (r *GormPlaceRepo) FindReviewsByUser(ctx context.Context, userID domain.UserID) ([]*domain.Review, error) {
	var models []ReviewModel
	if err := r.DB.WithContext(ctx).Where("user_id = ?", uuid.UUID(userID)).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find reviews by user: %w", err)
	}
	result := make([]*domain.Review, 0, len(models))
	for i := range models {
		result = append(result, toDomainReviewGorm(&models[i], ""))
	}
	return result, nil
}

func (r *GormPlaceRepo) FindReviewsByUserAndPlace(ctx context.Context, userID domain.UserID, placeID domain.PlaceID) ([]*domain.Review, error) {
	var models []ReviewModel
	if err := r.DB.WithContext(ctx).Where("user_id = ? AND place_id = ? AND is_approved = true", uuid.UUID(userID), uuid.UUID(placeID)).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find reviews by user and place: %w", err)
	}
	result := make([]*domain.Review, 0, len(models))
	for i := range models {
		result = append(result, toDomainReviewGorm(&models[i], ""))
	}
	return result, nil
}

func (r *GormPlaceRepo) UpdateReview(ctx context.Context, review *domain.Review) error {
	model := toReviewModel(review)
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update review: %w", err)
	}
	return nil
}

func (r *GormPlaceRepo) DeleteReview(ctx context.Context, id domain.ReviewID) error {
	if err := r.DB.WithContext(ctx).Delete(&ReviewModel{}, "id = ?", uuid.UUID(id)).Error; err != nil {
		return fmt.Errorf("failed to delete review: %w", err)
	}
	return nil
}

func (r *GormPlaceRepo) ModerateReview(ctx context.Context, id domain.ReviewID, approved bool, moderationComment string) error {
	updates := map[string]interface{}{
		"is_moderated": true,
		"is_approved":  approved,
	}
	if moderationComment != "" {
		updates["moderation_comment"] = moderationComment
	}
	if err := r.DB.WithContext(ctx).Model(&ReviewModel{}).Where("id = ?", uuid.UUID(id)).Updates(updates).Error; err != nil {
		return fmt.Errorf("failed to moderate review: %w", err)
	}
	return nil
}

func (r *GormPlaceRepo) FindPendingReviews(ctx context.Context, limit, offset int) ([]*domain.Review, error) {
	var rows []struct {
		ReviewModel
		Username string
	}
	if err := r.DB.WithContext(ctx).
		Table("Review r").
		Select("r.*, u.username").
		Joins("JOIN \"User\" u ON u.id = r.user_id").
		Where("r.is_moderated = false").
		Order("r.created_at ASC").
		Limit(limit).
		Offset(offset).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to get pending reviews: %w", err)
	}

	reviews := make([]*domain.Review, 0, len(rows))
	for _, row := range rows {
		var comment, modComment string
		if row.Comment != nil {
			comment = *row.Comment
		}
		if row.ModerationComment != nil {
			modComment = *row.ModerationComment
		}
		isMod, isApp := false, false
		if row.IsModerated != nil {
			isMod = *row.IsModerated
		}
		if row.IsApproved != nil {
			isApp = *row.IsApproved
		}
		var imageID uuid.UUID
		if row.ImageID != nil {
			imageID = *row.ImageID
		}

		rev := domain.NewReviewFromDB(
			row.ID, int(row.Rating), comment, row.VisitDate, row.CreatedAt,
			isMod, isApp, modComment, row.UserID, row.PlaceID, imageID, row.Username,
		)
		reviews = append(reviews, rev)
	}
	return reviews, nil
}

func (r *GormPlaceRepo) GetPopularPlacesReport(ctx context.Context, limit int, dateFrom, dateTo string) ([]domain.PlaceReportData, error) {
	var rows []struct {
		ID           uuid.UUID
		Name         string
		Category     string
		TripsCount   int64
		ReviewsCount int64
		AvgRating    float64
	}

	query := r.DB.WithContext(ctx).Table("Place p").
		Select(`p.id, p.name, p.category, 
				COALESCE(tp.trips_count, 0)::bigint AS trips_count, 
				COALESCE(p.reviews_count, 0)::bigint AS reviews_count, 
				COALESCE(p.avg_rating, 0)::numeric AS avg_rating`).
		Joins(`LEFT JOIN (
			SELECT place_id, COUNT(*) AS trips_count 
			FROM "TripPlace" 
			GROUP BY place_id
		) tp ON tp.place_id = p.id`).
		Order("trips_count DESC, p.reviews_count DESC").
		Limit(limit)

	if err := query.Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to get popular places report: %w", err)
	}

	result := make([]domain.PlaceReportData, 0, len(rows))
	for _, row := range rows {
		result = append(result, domain.PlaceReportData{
			PlaceID:      row.ID,
			Name:         row.Name,
			Category:     row.Category,
			TripsCount:   int(row.TripsCount),
			ReviewsCount: int(row.ReviewsCount),
			AvgRating:    row.AvgRating,
		})
	}
	return result, nil
}

func toPlaceModel(place *domain.Place) *PlaceModel {
	model := &PlaceModel{
		ID: place.GetId(), Name: place.GetName(), Category: place.GetCategory(), CityID: place.GetCityID(),
	}
	if desc := place.GetDescription(); desc != "" {
		model.Description = &desc
	}

	coords := place.GetCoordinates()
	model.Coordinates = pgtype.Point{
		P:     pgtype.Vec2{X: coords.Lng(), Y: coords.Lat()},
		Valid: true,
	}

	if addr := place.GetAddress(); addr != "" {
		model.Address = &addr
	}
	if hours := place.GetOpeningHours(); hours != "" {
		model.OpeningHours = &hours
	}
	if price := place.GetPriceInfo(); price != "" {
		model.PriceInfo = &price
	}
	if dur := place.GetAvgVisitDurationMin(); dur > 0 {
		d := int32(dur)
		model.AvgVisitDurationMin = &d
	}
	if rating := place.GetAvgRating(); rating > 0 {
		model.AvgRating = &rating
	}
	if count := place.GetReviewCnt(); count > 0 {
		c := int32(count)
		model.ReviewsCount = &c
	}
	if phone := place.GetContactPhone(); phone != "" {
		model.ContactPhone = &phone
	}
	if web := place.GetWebsite(); web != "" {
		model.Website = &web
	}
	if district := place.GetDistrictID(); district != uuid.Nil {
		model.DistrictID = &district
	}
	if img := place.GetImageID(); img != uuid.Nil {
		model.ImageID = &img
	}
	return model
}

func toDomainPlaceGorm(model *PlaceModel) (*domain.Place, error) {
	if model == nil {
		return nil, errors.New("place model is nil")
	}

	var coords domain.Coordinates
	if model.Coordinates.Valid {
		coords = domain.NewCoordinates(model.Coordinates.P.Y, model.Coordinates.P.X)
	}

	var avgRating float64
	if model.AvgRating != nil {
		avgRating = *model.AvgRating
	}
	var reviewsCount int32
	if model.ReviewsCount != nil {
		reviewsCount = *model.ReviewsCount
	}
	var avgVisitDuration int32
	if model.AvgVisitDurationMin != nil {
		avgVisitDuration = *model.AvgVisitDurationMin
	}
	var districtID, imageID uuid.UUID
	if model.DistrictID != nil {
		districtID = *model.DistrictID
	}
	if model.ImageID != nil {
		imageID = *model.ImageID
	}

	return domain.NewPlaceFromDB(
		model.ID, model.Name, model.Category, ptrToString(model.Description), coords,
		ptrToString(model.Address), ptrToString(model.OpeningHours), ptrToString(model.PriceInfo),
		avgVisitDuration, avgRating, reviewsCount, ptrToString(model.ContactPhone), ptrToString(model.Website),
		model.CityID, districtID, imageID,
	), nil
}

func toReviewModel(review *domain.Review) *ReviewModel {
	model := &ReviewModel{
		ID: review.GetId(), Rating: int32(review.GetRating()), VisitDate: review.GetVisitDate(),
		CreatedAt: time.Now(), UserID: review.GetUserID(), PlaceID: review.GetPlaceID(),
	}
	if comment := review.GetComment(); comment != "" {
		model.Comment = &comment
	}
	if img := review.GetImageID(); img != uuid.Nil {
		model.ImageID = &img
	}
	return model
}

func toDomainReviewGorm(model *ReviewModel, username string) *domain.Review {
	var comment, modComment string
	if model.Comment != nil {
		comment = *model.Comment
	}
	if model.ModerationComment != nil {
		modComment = *model.ModerationComment
	}
	isMod, isApp := false, false
	if model.IsModerated != nil {
		isMod = *model.IsModerated
	}
	if model.IsApproved != nil {
		isApp = *model.IsApproved
	}
	var imageID uuid.UUID
	if model.ImageID != nil {
		imageID = *model.ImageID
	}

	return domain.NewReviewFromDB(
		model.ID, int(model.Rating), comment, model.VisitDate, model.CreatedAt,
		isMod, isApp, modComment, model.UserID, model.PlaceID, imageID, username,
	)
}

func ptrToString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
