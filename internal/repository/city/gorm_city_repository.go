package city_repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/Neratus/geoguide/internal/domain"
	config "github.com/Neratus/geoguide/internal/repository/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// --- GORM Модели ---

type CityModel struct {
	ID          uuid.UUID    `gorm:"type:uuid;primaryKey"`
	Name        string       `gorm:"type:varchar(255);not null"`
	Population  *int64       `gorm:"type:bigint"`
	IsCapital   *bool        `gorm:"type:boolean"`
	Coordinates pgtype.Point `gorm:"type:point"` // Используем нативный тип pgx
	Description *string      `gorm:"type:text"`
	Timezone    *string      `gorm:"type:varchar(50)"`
	TravelTips  *string      `gorm:"type:text"`
	CountryID   uuid.UUID    `gorm:"type:uuid;not null"`
	ImageID     *uuid.UUID   `gorm:"type:uuid"`
}

func (CityModel) TableName() string {
	return "City"
}

type CityDistrictModel struct {
	ID          uuid.UUID    `gorm:"type:uuid;primaryKey"`
	Name        string       `gorm:"type:varchar(255);not null"`
	Description *string      `gorm:"type:text"`
	Coordinates pgtype.Point `gorm:"type:point"` // Используем нативный тип pgx
	CityID      uuid.UUID    `gorm:"type:uuid;not null"`
	ImageID     *uuid.UUID   `gorm:"type:uuid"`
}

func (CityDistrictModel) TableName() string {
	return "CityDistrict"
}

type TransportNodeModel struct {
	ID          uuid.UUID    `gorm:"type:uuid;primaryKey"`
	Name        string       `gorm:"type:varchar(255);not null"`
	Type        string       `gorm:"type:varchar(50);not null"`
	Coordinates pgtype.Point `gorm:"type:point"` // Используем нативный тип pgx
	Address     *string      `gorm:"type:text"`
	CityID      uuid.UUID    `gorm:"type:uuid;not null"`
	ImageID     *uuid.UUID   `gorm:"type:uuid"`
}

func (TransportNodeModel) TableName() string {
	return "TransportNode"
}

// --- Репозиторий ---

type GormCityRepo struct {
	DB *gorm.DB
}

func NewGormCityRepo(cfg *config.Config) (*GormCityRepo, error) {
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

	return &GormCityRepo{DB: db}, nil
}

func (r *GormCityRepo) Close() error {
	sqlDB, err := r.DB.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// --- City Methods ---

func (r *GormCityRepo) Save(ctx context.Context, city *domain.City) error {
	model := toCityModel(city)
	if model.ID == uuid.Nil {
		model.ID = uuid.New()
	}

	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to save city: %w", err)
	}
	city.SetId(model.ID)
	return nil
}

func (r *GormCityRepo) FindByID(ctx context.Context, id domain.CityID) (*domain.City, error) {
	var model CityModel
	if err := r.DB.WithContext(ctx).First(&model, "id = ?", uuid.UUID(id)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("city not found")
		}
		return nil, fmt.Errorf("failed to find city by ID: %w", err)
	}
	return toDomainCityGorm(&model)
}

func (r *GormCityRepo) FindByCountry(ctx context.Context, countryID domain.CountryID) ([]*domain.City, error) {
	var models []CityModel
	if err := r.DB.WithContext(ctx).Where("country_id = ?", uuid.UUID(countryID)).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find cities by country: %w", err)
	}

	cities := make([]*domain.City, 0, len(models))
	for i := range models {
		city, err := toDomainCityGorm(&models[i])
		if err != nil {
			return nil, err
		}
		cities = append(cities, city)
	}
	return cities, nil
}

func (r *GormCityRepo) FindByName(ctx context.Context, name string) (*domain.City, error) {
	var model CityModel
	if err := r.DB.WithContext(ctx).Where("name = ?", name).First(&model).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("city not found")
		}
		return nil, fmt.Errorf("failed to find city by name: %w", err)
	}
	return toDomainCityGorm(&model)
}

func (r *GormCityRepo) Update(ctx context.Context, city *domain.City) error {
	model := toCityModel(city)
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update city: %w", err)
	}
	return nil
}

func (r *GormCityRepo) Delete(ctx context.Context, id domain.CityID) error {
	if err := r.DB.WithContext(ctx).Delete(&CityModel{}, "id = ?", uuid.UUID(id)).Error; err != nil {
		return fmt.Errorf("failed to delete city: %w", err)
	}
	return nil
}

func (r *GormCityRepo) SearchCities(ctx context.Context, query string, limit, offset int) ([]*domain.City, error) {
	var models []CityModel
	db := r.DB.WithContext(ctx)
	if query != "" {
		db = db.Where("name ILIKE ?", "%"+query+"%")
	}

	if err := db.Order("name").Limit(limit).Offset(offset).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to search cities: %w", err)
	}

	cities := make([]*domain.City, 0, len(models))
	for i := range models {
		city, err := toDomainCityGorm(&models[i])
		if err != nil {
			return nil, err
		}
		cities = append(cities, city)
	}
	return cities, nil
}

// --- District Methods ---

func (r *GormCityRepo) SaveDistrict(ctx context.Context, district *domain.CityDistrict) error {
	model := toDistrictModel(district)
	if model.ID == uuid.Nil {
		model.ID = uuid.New()
	}

	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to save district: %w", err)
	}
	district.SetId(model.ID)
	return nil
}

func (r *GormCityRepo) FindDistrictsByCity(ctx context.Context, cityID domain.CityID) ([]*domain.CityDistrict, error) {
	var models []CityDistrictModel
	if err := r.DB.WithContext(ctx).Where("city_id = ?", uuid.UUID(cityID)).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find districts by city: %w", err)
	}

	districts := make([]*domain.CityDistrict, 0, len(models))
	for i := range models {
		d, err := toDomainDistrictGorm(&models[i])
		if err != nil {
			return nil, err
		}
		districts = append(districts, d)
	}
	return districts, nil
}

func (r *GormCityRepo) UpdateDistrict(ctx context.Context, district *domain.CityDistrict) error {
	model := toDistrictModel(district)
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update district: %w", err)
	}
	return nil
}

func (r *GormCityRepo) DeleteDistrict(ctx context.Context, id domain.CityDistrictID) error {
	if err := r.DB.WithContext(ctx).Delete(&CityDistrictModel{}, "id = ?", uuid.UUID(id)).Error; err != nil {
		return fmt.Errorf("failed to delete district: %w", err)
	}
	return nil
}

// --- TransportNode Methods ---

func (r *GormCityRepo) SaveTransportNode(ctx context.Context, node *domain.TransportNode) error {
	model := toTransportNodeModel(node)
	if model.ID == uuid.Nil {
		model.ID = uuid.New()
	}

	if err := r.DB.WithContext(ctx).Create(&model).Error; err != nil {
		return fmt.Errorf("failed to save transport node: %w", err)
	}
	node.SetId(model.ID)
	return nil
}

func (r *GormCityRepo) FindTransportNodeByID(ctx context.Context, id domain.NodeID) (*domain.TransportNode, error) {
	var model TransportNodeModel
	if err := r.DB.WithContext(ctx).First(&model, "id = ?", uuid.UUID(id)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("transport node not found")
		}
		return nil, fmt.Errorf("failed to find transport node by ID: %w", err)
	}
	return toDomainTransportNodeGorm(&model)
}

func (r *GormCityRepo) FindTransportNodesByCity(ctx context.Context, cityID domain.CityID) ([]*domain.TransportNode, error) {
	var models []TransportNodeModel
	if err := r.DB.WithContext(ctx).Where("city_id = ?", uuid.UUID(cityID)).Find(&models).Error; err != nil {
		return nil, fmt.Errorf("failed to find transport nodes by city: %w", err)
	}

	nodes := make([]*domain.TransportNode, 0, len(models))
	for i := range models {
		n, err := toDomainTransportNodeGorm(&models[i])
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

func (r *GormCityRepo) UpdateTransportNode(ctx context.Context, node *domain.TransportNode) error {
	model := toTransportNodeModel(node)
	if err := r.DB.WithContext(ctx).Save(&model).Error; err != nil {
		return fmt.Errorf("failed to update transport node: %w", err)
	}
	return nil
}

func (r *GormCityRepo) DeleteTransportNode(ctx context.Context, id domain.NodeID) error {
	if err := r.DB.WithContext(ctx).Delete(&TransportNodeModel{}, "id = ?", uuid.UUID(id)).Error; err != nil {
		return fmt.Errorf("failed to delete transport node: %w", err)
	}
	return nil
}

// --- Helper Conversion Functions ---

func toCityModel(city *domain.City) *CityModel {
	model := &CityModel{
		ID:        city.GetId(),
		Name:      city.GetName(),
		CountryID: city.GetCountryId(),
	}

	if pop := city.GetPopulation(); pop > 0 {
		model.Population = &pop
	}
	if isCap := city.IsCapital(); isCap {
		model.IsCapital = &isCap
	}

	coords := city.GetCoordinates()
	model.Coordinates = pgtype.Point{
		P:     pgtype.Vec2{X: coords.Lng(), Y: coords.Lat()},
		Valid: true,
	}

	if desc := city.GetDescription(); desc != "" {
		model.Description = &desc
	}
	if tz := city.GetTimezone(); tz != "" {
		model.Timezone = &tz
	}
	if tips := city.GetTravelTips(); tips != "" {
		model.TravelTips = &tips
	}
	if imgID := city.GetImageId(); imgID != uuid.Nil {
		model.ImageID = &imgID
	}

	return model
}

func toDomainCityGorm(model *CityModel) (*domain.City, error) {
	if model == nil {
		return nil, errors.New("city model is nil")
	}

	var population int64
	if model.Population != nil {
		population = *model.Population
	}

	var isCapital bool
	if model.IsCapital != nil {
		isCapital = *model.IsCapital
	}

	var coords domain.Coordinates
	if model.Coordinates.Valid {
		coords = domain.NewCoordinates(model.Coordinates.P.Y, model.Coordinates.P.X)
	}

	return domain.NewCityFromDB(
		model.ID,
		model.Name,
		population,
		isCapital,
		coords,
		ptrToString(model.Description),
		ptrToString(model.Timezone),
		ptrToString(model.TravelTips),
		model.CountryID,
		ptrToUUID(model.ImageID),
	), nil
}

func toDistrictModel(district *domain.CityDistrict) *CityDistrictModel {
	model := &CityDistrictModel{
		ID:     district.GetId(),
		Name:   district.GetName(),
		CityID: district.GetCityId(),
	}

	coords := district.GetCoordinates()
	model.Coordinates = pgtype.Point{
		P:     pgtype.Vec2{X: coords.Lng(), Y: coords.Lat()},
		Valid: true,
	}

	if desc := district.GetDescription(); desc != "" {
		model.Description = &desc
	}
	if imgID := district.GetImageId(); imgID != uuid.Nil {
		model.ImageID = &imgID
	}

	return model
}

func toDomainDistrictGorm(model *CityDistrictModel) (*domain.CityDistrict, error) {
	if model == nil {
		return nil, errors.New("district model is nil")
	}

	var coords domain.Coordinates
	if model.Coordinates.Valid {
		coords = domain.NewCoordinates(model.Coordinates.P.Y, model.Coordinates.P.X)
	}

	return domain.NewCityDistrictFromDB(
		model.ID,
		model.Name,
		ptrToString(model.Description),
		coords,
		model.CityID,
		ptrToUUID(model.ImageID),
	), nil
}

func toTransportNodeModel(node *domain.TransportNode) *TransportNodeModel {
	model := &TransportNodeModel{
		ID:     node.GetId(),
		Name:   node.GetName(),
		Type:   string(node.GetNodeType()),
		CityID: node.GetCityID(),
	}

	coords := node.GetCoordinates()
	model.Coordinates = pgtype.Point{
		P:     pgtype.Vec2{X: coords.Lng(), Y: coords.Lat()},
		Valid: true,
	}

	if addr := node.GetAddress(); addr != "" {
		model.Address = &addr
	}
	if imgID := node.GetImageID(); imgID != uuid.Nil {
		model.ImageID = &imgID
	}

	return model
}

func toDomainTransportNodeGorm(model *TransportNodeModel) (*domain.TransportNode, error) {
	if model == nil {
		return nil, errors.New("transport node model is nil")
	}

	var coords domain.Coordinates
	if model.Coordinates.Valid {
		coords = domain.NewCoordinates(model.Coordinates.P.Y, model.Coordinates.P.X)
	}

	return domain.NewTransportNodeFromDB(
		model.ID,
		model.Name,
		model.Type,
		coords,
		ptrToString(model.Address),
		model.CityID,
		ptrToUUID(model.ImageID),
	), nil
}

// --- Utility functions for pointers ---

func ptrToString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func ptrToUUID(u *uuid.UUID) uuid.UUID {
	if u == nil {
		return uuid.Nil
	}
	return *u
}
