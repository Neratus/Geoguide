package country_repo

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

type CountryModel struct {
	ID               uuid.UUID  `gorm:"type:uuid;primaryKey"`
	Name             string     `gorm:"type:varchar(255);not null"`
	Area             *float64   `gorm:"type:numeric"`
	Population       *int64     `gorm:"type:bigint"`
	Gdp              *float64   `gorm:"type:numeric"`
	Currency         *string    `gorm:"type:varchar(3)"`
	VisaRequirements *string    `gorm:"type:text"`
	Description      *string    `gorm:"type:text"`
	SafetyTips       *string    `gorm:"type:text"`
	BestSeason       *string    `gorm:"type:varchar(50)"`
	Language         *string    `gorm:"type:varchar(100)"`
	PhoneCode        *string    `gorm:"type:varchar(10)"`
	Religion         *string    `gorm:"type:varchar(100)"`
	CapitalID        *uuid.UUID `gorm:"type:uuid"`
	ImageID          *uuid.UUID `gorm:"type:uuid"`
}

func (CountryModel) TableName() string {
	return "Country"
}

type HolidayModel struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey"`
	Name        string     `gorm:"type:varchar(255);not null"`
	Date        time.Time  `gorm:"type:date;not null"`
	Description *string    `gorm:"type:text"`
	Traditions  *string    `gorm:"type:text"`
	History     *string    `gorm:"type:text"`
	IsNational  bool       `gorm:"type:boolean;not null"`
	CountryID   uuid.UUID  `gorm:"type:uuid;not null"`
	ImageID     *uuid.UUID `gorm:"type:uuid"`
}

func (HolidayModel) TableName() string {
	return "Holiday"
}

type GormCountryRepo struct {
	DB *gorm.DB
}

func NewGormCountryRepo(cfg *config.Config) (*GormCountryRepo, error) {
	pgCfg := cfg.Database.Postgres
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		pgCfg.Host,
		pgCfg.Port,
		pgCfg.User,
		pgCfg.Password,
		pgCfg.DBName,
		pgCfg.SSLMode,
	)

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	return &GormCountryRepo{DB: db}, nil
}

func (r *GormCountryRepo) Close() error {
	sqlDB, err := r.DB.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func (r *GormCountryRepo) Save(ctx context.Context, country *domain.Country) error {
	model := toCountryModel(country)
	if model.ID == uuid.Nil {
		model.ID = uuid.New()
	}

	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to save country: %w", err)
	}

	country.SetId(model.ID)
	return nil
}

func (r *GormCountryRepo) FindByID(ctx context.Context, id domain.CountryID) (*domain.Country, error) {
	var model CountryModel
	if err := r.DB.WithContext(ctx).First(&model, "id = ?", uuid.UUID(id)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("country not found")
		}
		return nil, fmt.Errorf("failed to find country by ID: %w", err)
	}
	return toDomainCountryGorm(&model)
}

func (r *GormCountryRepo) FindAll(ctx context.Context) ([]*domain.Country, error) {
	var models []CountryModel
	if err := r.DB.WithContext(ctx).Limit(200).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to get countries: %w", err)
	}

	result := make([]*domain.Country, 0, len(models))
	for i := range models {
		country, err := toDomainCountryGorm(&models[i])
		if err != nil {
			return nil, fmt.Errorf("failed to convert country: %w", err)
		}
		result = append(result, country)
	}
	return result, nil
}

func (r *GormCountryRepo) FindByName(ctx context.Context, name string) (*domain.Country, error) {
	var model CountryModel
	if err := r.DB.WithContext(ctx).Where("name = ?", name).First(&model).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("country not found")
		}
		return nil, fmt.Errorf("failed to find country by name: %w", err)
	}
	return toDomainCountryGorm(&model)
}

func (r *GormCountryRepo) Update(ctx context.Context, country *domain.Country) error {
	model := toCountryModel(country)
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update country: %w", err)
	}
	return nil
}

func (r *GormCountryRepo) Delete(ctx context.Context, id domain.CountryID) error {
	if err := r.DB.WithContext(ctx).Delete(&CountryModel{}, "id = ?", uuid.UUID(id)).Error; err != nil {
		return fmt.Errorf("failed to delete country: %w", err)
	}
	return nil
}

func (r *GormCountryRepo) SaveHoliday(ctx context.Context, holiday *domain.Holiday) error {
	model := toHolidayModel(holiday)
	if model.ID == uuid.Nil {
		model.ID = uuid.New()
	}

	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to save holiday: %w", err)
	}

	holiday.SetId(model.ID)
	return nil
}

func (r *GormCountryRepo) FindHolidayByID(ctx context.Context, id domain.HolidayID) (*domain.Holiday, error) {
	var model HolidayModel
	if err := r.DB.WithContext(ctx).First(&model, "id = ?", uuid.UUID(id)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("holiday not found")
		}
		return nil, fmt.Errorf("failed to find holiday by ID: %w", err)
	}
	return toDomainHoliday(&model)
}

func (r *GormCountryRepo) FindHolidaysByCountry(ctx context.Context, countryID domain.CountryID) ([]*domain.Holiday, error) {
	var models []HolidayModel
	if err := r.DB.WithContext(ctx).Where("country_id = ?", uuid.UUID(countryID)).Limit(30).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find holidays by country: %w", err)
	}

	result := make([]*domain.Holiday, 0, len(models))
	for i := range models {
		holiday, err := toDomainHoliday(&models[i])
		if err != nil {
			return nil, fmt.Errorf("failed to convert holiday: %w", err)
		}
		result = append(result, holiday)
	}
	return result, nil
}

func (r *GormCountryRepo) FindHolidaysByDate(ctx context.Context, date string) ([]*domain.Holiday, error) {
	parsedDate, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, fmt.Errorf("invalid date format: %w", err)
	}

	var models []HolidayModel
	if err := r.DB.WithContext(ctx).Where("date = ?", parsedDate).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find holidays by date: %w", err)
	}

	result := make([]*domain.Holiday, 0, len(models))
	for i := range models {
		holiday, err := toDomainHoliday(&models[i])
		if err != nil {
			return nil, fmt.Errorf("failed to convert holiday: %w", err)
		}
		result = append(result, holiday)
	}
	return result, nil
}

func (r *GormCountryRepo) UpdateHoliday(ctx context.Context, holiday *domain.Holiday) error {
	model := toHolidayModel(holiday)
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update holiday: %w", err)
	}
	return nil
}

func (r *GormCountryRepo) DeleteHoliday(ctx context.Context, id domain.HolidayID) error {
	if err := r.DB.WithContext(ctx).Delete(&HolidayModel{}, "id = ?", uuid.UUID(id)).Error; err != nil {
		return fmt.Errorf("failed to delete holiday: %w", err)
	}
	return nil
}

func toCountryModel(country *domain.Country) *CountryModel {
	model := &CountryModel{
		ID:   country.GetId(),
		Name: country.GetName(),
	}

	if area := country.GetArea(); area > 0 {
		model.Area = &area
	}
	if pop := country.GetPopulation(); pop > 0 {
		model.Population = &pop
	}
	if gdp := country.GetGdp(); gdp > 0 {
		model.Gdp = &gdp
	}
	if curr := country.GetCurrency(); curr != "" {
		model.Currency = &curr
	}
	if visa := country.GetVisaRequirements(); visa != "" {
		model.VisaRequirements = &visa
	}
	if desc := country.GetDescription(); desc != "" {
		model.Description = &desc
	}
	if safety := country.GetSafetyTips(); safety != "" {
		model.SafetyTips = &safety
	}
	if season := country.GetBestSeason(); season != "" {
		model.BestSeason = &season
	}
	if lang := country.GetLanguage(); lang != "" {
		model.Language = &lang
	}
	if phone := country.GetPhoneCode(); phone != "" {
		model.PhoneCode = &phone
	}
	if rel := country.GetReligion(); rel != "" {
		model.Religion = &rel
	}
	if capID := country.GetCapitalID(); capID != uuid.Nil {
		model.CapitalID = &capID
	}
	if imgID := country.GetImageID(); imgID != uuid.Nil {
		model.ImageID = &imgID
	}

	return model
}

func toDomainCountryGorm(model *CountryModel) (*domain.Country, error) {
	if model == nil {
		return nil, errors.New("country model is nil")
	}

	var area, gdp float64
	if model.Area != nil {
		area = *model.Area
	}
	if model.Gdp != nil {
		gdp = *model.Gdp
	}

	var population int64
	if model.Population != nil {
		population = *model.Population
	}

	var capitalID, imageID uuid.UUID
	if model.CapitalID != nil {
		capitalID = *model.CapitalID
	}
	if model.ImageID != nil {
		imageID = *model.ImageID
	}

	return domain.NewCountryFromDB(
		model.ID,
		model.Name,
		area,
		gdp,
		population,
		*model.Currency,
		*model.VisaRequirements,
		*model.Description,
		*model.SafetyTips,
		*model.BestSeason,
		*model.Language,
		*model.PhoneCode,
		*model.Religion,
		capitalID,
		imageID,
	), nil
}

func toHolidayModel(holiday *domain.Holiday) *HolidayModel {
	model := &HolidayModel{
		ID:         holiday.GetId(),
		Name:       holiday.GetName(),
		Date:       holiday.GetDate(),
		IsNational: holiday.IsNational(),
		CountryID:  holiday.GetCountryID(),
	}

	if desc := holiday.GetDescription(); desc != "" {
		model.Description = &desc
	}
	if trad := holiday.GetTraditions(); trad != "" {
		model.Traditions = &trad
	}
	if hist := holiday.GetHistory(); hist != "" {
		model.History = &hist
	}
	if imgID := holiday.GetImageID(); imgID != uuid.Nil {
		model.ImageID = &imgID
	}

	return model
}

func toDomainHoliday(model *HolidayModel) (*domain.Holiday, error) {
	if model == nil {
		return nil, errors.New("holiday model is nil")
	}

	return domain.NewHolidayFromDB(
		model.ID,
		model.Name,
		model.Date,
		*model.Description,
		*model.Traditions,
		*model.History,
		model.IsNational,
		model.CountryID,
		*model.ImageID,
	), nil
}
