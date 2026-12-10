package interfaces

import (
	"context"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
)

type ProfilePatch struct {
	Username, Phone, CountryOfResidence, AvatarURL *string
	BirthDate                                      *time.Time
	FavoriteCategories                             []string
}

type ProfileRepository interface {
	UpdateProfile(context.Context, domain.UserID, ProfilePatch) error
}
